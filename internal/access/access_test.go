package access

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

var cheap = Cost{Passes: 1, Memory: 64, Threads: 1}

const goodPassword = "correct horse battery"

func newAccess(t *testing.T) *Access {
	t.Helper()
	database, err := store.Create(t.Context(), filepath.Join(t.TempDir(), "notes.db"), store.Key{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	return New(database, cheap)
}

// wait moves the clock.
func (a *Access) wait(duration time.Duration) {
	now := a.now().Add(duration)
	a.now = func() time.Time { return now }
}

func requireError(t *testing.T, action string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s: got %v, want %v", action, err, want)
	}
}

func TestPassword(t *testing.T) {
	a := newAccess(t)
	ctx, owner := t.Context(), notes.Owner()
	_, _, err := a.LogIn(ctx, "")
	requireError(t, "an empty password when none is set", err, ErrDenied)
	for name, password := range map[string]string{"short": "elevenchars", "large": strings.Repeat("x", MaxPasswordSize+1), "not UTF-8": goodPassword + "\xff"} {
		requireError(t, name, a.SetPassword(ctx, owner, password), ErrBadPassword)
	}
	if err := a.SetPassword(ctx, owner, "éééééééééééé"); err != nil {
		t.Errorf("twelve characters: %v", err)
	}
	if _, _, err := a.LogIn(ctx, strings.Repeat("e\u0301", 12)); err != nil {
		t.Errorf("the same characters, written in the other way: %v", err)
	}
	if err := a.SetPassword(ctx, owner, goodPassword); err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []string{"", goodPassword + " ", strings.ToUpper(goodPassword), "éééééééééééé", strings.Repeat("x", MaxPasswordSize+1)} {
		_, _, err := a.LogIn(ctx, wrong)
		requireError(t, "a wrong password", err, ErrDenied)
	}
	session, secret, err := a.LogIn(ctx, goodPassword)
	if err != nil || session.Login != "password" {
		t.Fatalf("got %+v, %v", session, err)
	}
	if err := a.SetPassword(ctx, owner, goodPassword); err != nil {
		t.Fatal(err)
	}
	_, err = a.FindSession(ctx, secret)
	requireError(t, "a session from before the password was set again", err, ErrDenied)

	_, secret, err = a.LogIn(ctx, goodPassword)
	if err != nil {
		t.Fatal(err)
	}
	for _, wasSet := range []bool{true, false} {
		if got, err := a.RemovePassword(ctx, owner); err != nil || got != wasSet {
			t.Errorf("remove: got %v, %v", got, err)
		}
	}
	_, err = a.FindSession(ctx, secret)
	requireError(t, "a session after the password was removed", err, ErrDenied)
	_, _, err = a.LogIn(ctx, goodPassword)
	requireError(t, "a removed password", err, ErrDenied)
}

// Setting the password is what the owner does after a leak, so a link from before must not open the door again.
func TestAChangeOfThePasswordEndsLinks(t *testing.T) {
	a := newAccess(t)
	ctx, owner := t.Context(), notes.Owner()
	for name, change := range map[string]func() error{
		"set":    func() error { return a.SetPassword(ctx, owner, goodPassword) },
		"remove": func() error { _, err := a.RemovePassword(ctx, owner); return err },
	} {
		code, _, err := a.ReplaceLink(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		pairing := newPairingCode(t, a)
		if err := change(); err != nil {
			t.Fatal(err)
		}
		_, _, err = a.UseLink(ctx, code)
		requireError(t, "a link from before: "+name, err, ErrDenied)
		_, _, err = a.PairDevice(ctx, pairing.Secret, "laptop")
		requireError(t, "a pairing code from before: "+name, err, ErrDenied)
	}
}

func TestTheTimeOfALoginDoesNotTellWhetherAPasswordIsSet(t *testing.T) {
	without, with := newAccess(t), newAccess(t)
	for _, a := range []*Access{without, with} {
		a.cost = Cost{Passes: 2, Memory: 16 << 10, Threads: 1} // Enough to stand out from everything else.
	}
	if err := with.SetPassword(t.Context(), notes.Owner(), goodPassword); err != nil {
		t.Fatal(err)
	}
	shortestWithout, shortestWith := time.Hour, time.Hour
	try := func(a *Access, shortest *time.Duration) {
		start := time.Now()
		_, _, err := a.LogIn(t.Context(), "a wrong password")
		*shortest = min(*shortest, time.Since(start))
		requireError(t, "a wrong password", err, ErrDenied)
	}
	// Other programs only make a login slower, maybe for a while: so the two take turns, and try more often if the times differ.
	const fewest, most = 7, 50
	for tries := 1; tries <= most; tries++ {
		try(without, &shortestWithout)
		try(with, &shortestWith)
		if tries >= fewest && shortestWithout >= shortestWith/2 && shortestWith >= shortestWithout/2 {
			return
		}
	}
	t.Errorf("a wrong login takes %v without a password, and %v with one", shortestWithout, shortestWith)
}

func TestRecommendedCost(t *testing.T) {
	hash := hashPassword(goodPassword, RecommendedCost)
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=65536,t=3,p=4$") {
		t.Errorf("got %s", hash)
	}
	if isRight, err := matchesPassword(goodPassword, hash); err != nil || !isRight {
		t.Errorf("got %v, %v", isRight, err)
	}
	if isRight, err := matchesPassword(goodPassword+"!", hash); err != nil || isRight {
		t.Errorf("a wrong password: got %v, %v", isRight, err)
	}
	if hash == hashPassword(goodPassword, RecommendedCost) {
		t.Error("two hashes of a password are the same")
	}
}

func TestDamagedPassword(t *testing.T) {
	good := hashPassword(goodPassword, cheap)
	for _, damaged := range []string{"", "x", good[:40], strings.Replace(good, "m=64", "m=4000000000", 1), strings.Replace(good, "t=1", "t=0", 1), good + "!"} {
		_, err := matchesPassword(goodPassword, damaged)
		requireError(t, damaged, err, store.ErrDamaged)
	}
}

// A password that is changed while an older one is being checked must not leave a session behind.
func TestPasswordChangedDuringALogin(t *testing.T) {
	a := newAccess(t)
	if err := a.SetPassword(t.Context(), notes.Owner(), goodPassword); err != nil {
		t.Fatal(err)
	}
	calls := 0
	a.now = func() time.Time {
		if calls++; calls == 1 { // The start of the session, after the check of the password.
			if err := New(a.store, cheap).SetPassword(t.Context(), notes.Owner(), "another password"); err != nil {
				t.Error(err)
			}
		}
		return time.Now()
	}
	_, _, err := a.LogIn(t.Context(), goodPassword)
	requireError(t, "the old password", err, ErrDenied)
	if sessions, err := a.Sessions(t.Context(), notes.Owner()); err != nil || len(sessions) > 0 {
		t.Errorf("got %v, %v", sessions, err)
	}
}

func TestSessions(t *testing.T) {
	a := newAccess(t)
	ctx, owner := t.Context(), notes.Owner()
	logIn := func() (Session, string) {
		t.Helper()
		code, _, err := a.ReplaceLink(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		session, secret, err := a.UseLink(ctx, code)
		if err != nil {
			t.Fatal(err)
		}
		return session, secret
	}
	first, firstSecret := logIn()
	a.wait(time.Hour)
	second, secondSecret := logIn()
	if found, err := a.FindSession(ctx, firstSecret); err != nil || found != first {
		t.Errorf("got %+v, %v, want %+v", found, err, first)
	}
	for _, wrong := range []string{"", first.ID, firstSecret[1:], strings.ToLower(firstSecret)} {
		_, err := a.FindSession(ctx, wrong)
		requireError(t, "a wrong secret", err, ErrDenied)
	}
	if found, err := a.Sessions(ctx, owner); err != nil || !slices.Equal(found, []Session{second, first}) {
		t.Errorf("got %+v, %v", found, err)
	}
	a.wait(SessionLifetime - time.Hour)
	_, err := a.FindSession(ctx, firstSecret)
	requireError(t, "a session after seven days", err, ErrDenied)
	if found, err := a.Sessions(ctx, owner); err != nil || !slices.Equal(found, []Session{second}) {
		t.Errorf("got %+v, %v", found, err)
	}
	if err := a.EndSession(ctx, owner, second.ID); err != nil {
		t.Fatal(err)
	}
	requireError(t, "end it again", a.EndSession(ctx, owner, second.ID), notes.ErrNotFound)
	_, err = a.FindSession(ctx, secondSecret)
	requireError(t, "an ended session", err, ErrDenied)

	_, third := logIn()
	if err := a.EndSessions(ctx, owner); err != nil {
		t.Fatal(err)
	}
	_, err = a.FindSession(ctx, third)
	requireError(t, "a session after all have ended", err, ErrDenied)
}

func TestLinks(t *testing.T) {
	a := newAccess(t)
	ctx, owner := t.Context(), notes.Owner()
	newLink := func() string {
		t.Helper()
		code, _, err := a.ReplaceLink(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		return code
	}
	denied := func(what, code string) {
		t.Helper()
		_, _, err := a.UseLink(ctx, code)
		requireError(t, what, err, ErrDenied)
	}
	waits := func(want bool) {
		t.Helper()
		if isThere, err := a.HasLink(ctx, owner); err != nil || isThere != want {
			t.Errorf("a link waits: %v, %v, want %v", isThere, err, want)
		}
	}
	denied("no code", "")
	newPairingCode(t, a)
	waits(false)
	old, code := newLink(), newLink()
	waits(true)
	denied("a replaced link", old)
	var group sync.WaitGroup
	var mutex sync.Mutex
	accepted := 0
	for range 8 {
		group.Go(func() {
			if _, _, err := a.UseLink(ctx, code); err == nil {
				mutex.Lock()
				accepted++
				mutex.Unlock()
			} else if !errors.Is(err, ErrDenied) {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if accepted != 1 {
		t.Errorf("the link worked %d times", accepted)
	}
	waits(false)
	code = newLink()
	a.wait(LinkLifetime)
	waits(false)
	denied("a link after ten minutes", code)
	code = newLink()
	if err := a.RemoveLinks(ctx, owner); err != nil {
		t.Fatal(err)
	}
	denied("a removed link", code)
}

func TestTokens(t *testing.T) {
	a := newAccess(t)
	ctx, owner := t.Context(), notes.Owner()
	start := a.now()
	created, secret, err := a.CreateToken(ctx, owner, "helper", notes.AppendAccess, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !ContainsSecret("x/"+secret+"y") || ContainsSecret("knoten_short") {
		t.Error("tokens are not recognised")
	}
	found, err := a.FindToken(ctx, secret)
	if err != nil || found != created {
		t.Errorf("got %+v, %v, want %+v", found, err, created)
	}
	requireError(t, "the agent as the owner", found.Viewer().RequireOwner(), notes.ErrForbidden)
	for _, wrong := range []string{"", secret[7:], secret[:len(secret)-1], secret + "A", strings.ToLower(secret)} {
		_, err := a.FindToken(ctx, wrong)
		requireError(t, "a wrong token", err, ErrDenied)
	}
	_, _, err = a.CreateToken(ctx, owner, "helper", notes.ReadAccess, time.Time{})
	requireError(t, "the same name", err, ErrNameTaken)
	_, _, err = a.CreateToken(ctx, owner, "a\nb", notes.ReadAccess, time.Time{})
	requireError(t, "a bad name", err, ErrBadToken)
	_, _, err = a.CreateToken(ctx, owner, "other", 0, time.Time{})
	requireError(t, "no access", err, ErrBadToken)
	_, _, err = a.CreateToken(ctx, owner, "other", notes.WriteAccess+1, time.Time{})
	requireError(t, "too much access", err, ErrBadToken)
	_, _, err = a.CreateToken(ctx, owner, "other", notes.ReadAccess, start.Add(-time.Second))
	requireError(t, "an end in the past", err, ErrBadToken)

	if !a.NeedsUseRecorded(found.LastUsed) {
		t.Error("the first use is not recorded")
	}
	if err := a.RecordUse(ctx, found.Name); err != nil {
		t.Fatal(err)
	}
	found, err = a.FindToken(ctx, secret)
	if err != nil || !found.LastUsed.Equal(a.thisHour()) || a.NeedsUseRecorded(found.LastUsed) {
		t.Errorf("got %+v, %v", found, err)
	}
	a.wait(time.Hour)
	_, err = a.FindToken(ctx, secret)
	requireError(t, "an expired token", err, ErrDenied)

	_, lasting, err := a.CreateToken(ctx, owner, "lasting", notes.WriteAccess, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	revoked, err := a.RevokeToken(ctx, owner, "lasting")
	if err != nil || revoked.Revoked.IsZero() {
		t.Errorf("got %+v, %v", revoked, err)
	}
	_, err = a.FindToken(ctx, lasting)
	requireError(t, "a revoked token", err, ErrDenied)
	a.wait(time.Hour)
	if again, err := a.RevokeToken(ctx, owner, "lasting"); err != nil || again != revoked {
		t.Errorf("revoked again: got %+v, %v", again, err)
	}
	_, _, err = a.CreateToken(ctx, owner, "lasting", notes.ReadAccess, time.Time{})
	requireError(t, "the name of a revoked token", err, ErrNameTaken)
	_, err = a.RevokeToken(ctx, owner, "nobody")
	requireError(t, "an unknown token", err, notes.ErrNotFound)
	if all, err := a.Tokens(ctx, owner); err != nil || len(all) != 2 || all[0].Name != "helper" || all[1] != revoked {
		t.Errorf("got %+v, %v", all, err)
	}
}

func TestUnknownKindOfTokenOpensNothing(t *testing.T) {
	a := newAccess(t)
	_, secret, err := a.CreateToken(t.Context(), notes.Owner(), "device", notes.WriteAccess, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	err = a.store.Write(t.Context(), func(transaction *sql.Tx) error {
		_, err := transaction.ExecContext(t.Context(), `UPDATE access_tokens SET kind = 'device'`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.FindToken(t.Context(), secret)
	requireError(t, "a token of another kind", err, ErrDenied)
	_, err = a.RevokeToken(t.Context(), notes.Owner(), "device")
	requireError(t, "revoke it as an agent", err, notes.ErrNotFound)
}

func TestOnlyTheOwnerManagesAccess(t *testing.T) {
	a := newAccess(t)
	ctx := t.Context()
	for _, viewer := range []notes.Viewer{{}, notes.Agent("helper", notes.WriteAccess)} {
		_, _, createErr := a.CreateToken(ctx, viewer, "new", notes.ReadAccess, time.Time{})
		_, listErr := a.Tokens(ctx, viewer)
		_, revokeErr := a.RevokeToken(ctx, viewer, "new")
		_, sessionsErr := a.Sessions(ctx, viewer)
		_, _, linkErr := a.ReplaceLink(ctx, viewer)
		_, hasLinkErr := a.HasLink(ctx, viewer)
		_, removeErr := a.RemovePassword(ctx, viewer)
		_, _, codeErr := a.ReplacePairingCode(ctx, viewer, "https://notes.example.org")
		_, devicesErr := a.Devices(ctx, viewer)
		_, removeDeviceErr := a.RemoveDevice(ctx, viewer, "x")
		for position, err := range []error{hasLinkErr, codeErr, devicesErr, removeDeviceErr, createErr, listErr, revokeErr, sessionsErr, linkErr, removeErr, a.SetPassword(ctx, viewer, goodPassword),
			a.EndSession(ctx, viewer, "x"), a.EndSessions(ctx, viewer), a.RemoveLinks(ctx, viewer)} {
			if err == nil || !errors.Is(err, notes.ErrForbidden) && !errors.Is(err, notes.ErrNoViewer) {
				t.Errorf("call %d: got %v", position, err)
			}
		}
	}
}

// No secret may be in the database in a readable form.
func TestSecretsAreNotStored(t *testing.T) {
	a := newAccess(t)
	ctx, owner := t.Context(), notes.Owner()
	if err := a.SetPassword(ctx, owner, goodPassword); err != nil {
		t.Fatal(err)
	}
	_, session, sessionErr := a.LogIn(ctx, goodPassword)
	link, _, linkErr := a.ReplaceLink(ctx, owner)
	_, token, tokenErr := a.CreateToken(ctx, owner, "helper", notes.ReadAccess, time.Time{})
	_, device, deviceErr := a.PairDevice(ctx, newPairingCode(t, a).Secret, "laptop")
	pairing := newPairingCode(t, a).Secret
	if err := errors.Join(sessionErr, linkErr, tokenErr, deviceErr); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "copy.db")
	if err := a.store.Backup(ctx, path); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "$argon2id$") {
		t.Error("the copy does not hold the hash of the password, so this test proves nothing")
	}
	for name, secret := range map[string]string{"password": goodPassword, "session": session, "link": link, "token": strings.TrimPrefix(token, tokenPrefix),
		"device": strings.TrimPrefix(device, devicePrefix), "pairing code": strings.TrimPrefix(pairing, pairingPrefix)} {
		if strings.Contains(string(content), secret) {
			t.Errorf("the database holds the %s", name)
		}
	}
}

// This package may use SQL, but only on its own tables.
func TestOnlyOwnTables(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	table := regexp.MustCompile(`\b(?:FROM|INTO|JOIN|UPDATE)\s+(\w+)`)
	found := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range table.FindAllStringSubmatch(string(content), -1) {
			if found++; !strings.HasPrefix(match[1], "access_") && match[1] != "SET" {
				t.Errorf("%s uses the table %s", file, match[1])
			}
		}
	}
	if found < 10 {
		t.Errorf("only %d uses of tables were found", found)
	}
}
