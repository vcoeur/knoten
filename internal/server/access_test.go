package server

import (
	"database/sql"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

var placeholders = strings.NewReplacer("{$}", "", "{id}", noID, "{revision}", "AAAAAAAAAAAAAAAAAAAAAAAAAA", "{hash}", strings.Repeat("0", 64), "{name...}", "nothing.js", "{session}", "nobody", "{device}", "nobody")

// Every route is asked by every kind of visitor. One that may use it can still get another error, for a note that does not exist.
func TestWhoMayUseEachRoute(t *testing.T) {
	r := newServer(t)
	expired, revoked := "", ""
	for name, secret := range map[string]*string{"expired": &expired, "revoked": &revoked} {
		_, made, err := r.Access.CreateToken(t.Context(), notes.Owner(), name, notes.WriteAccess, time.Now().Add(100*time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		*secret = made
	}
	if _, err := r.Access.RevokeToken(t.Context(), notes.Owner(), "revoked"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(110 * time.Millisecond)
	removed := r.device("removed")
	for _, found := range r.devices() {
		if _, err := r.Access.RemoveDevice(t.Context(), notes.Owner(), found.ID); err != nil {
			t.Fatal(err)
		}
	}
	other := r.device("other")
	ended := r.logIn()
	r.ask("DELETE", "/api/v2/sessions", "", ended, r.origin()).require(http.StatusOK)
	r.secrets.perAddress.atOnce, r.secrets.inTotal.atOnce = 1e6, 1e6 // This test is not about guessing.

	fixed := func(has level, headers ...header) func() (level, []header) {
		return func() (level, []header) { return has, headers }
	}
	visitors := map[string]func() (level, []header){
		"nobody":                    fixed(anyone),
		"wrong token":               fixed(anyone, bearer("knoten_"+strings.Repeat("A", 52))),
		"no real token":             fixed(anyone, bearer("x")),
		"another scheme":            fixed(anyone, "Authorization: Basic b3duZXI6b3duZXI="),
		"expired token":             fixed(anyone, bearer(expired)),
		"revoked token":             fixed(anyone, bearer(revoked)),
		"ended session":             fixed(anyone, ended, r.origin()),
		"wrong session":             fixed(anyone, header("Cookie: "+r.site.cookieName+"=x"), r.origin()),
		"reader":                    fixed(reader, r.token("reader", notes.ReadAccess)),
		"appender":                  fixed(appender, r.token("appender", notes.AppendAccess)),
		"writer":                    fixed(writer, r.token("writer", notes.WriteAccess)),
		"device":                    fixed(device, r.device("laptop")),
		"removed device":            fixed(anyone, removed),
		"wrong device":              fixed(anyone, bearer("knoten_device_"+strings.Repeat("A", 52))),
		"device and a session":      func() (level, []header) { return device, []header{r.logIn(), r.origin(), other} },
		"owner":                     func() (level, []header) { return owner, []header{r.logIn(), r.origin()} },
		"wrong token and a session": func() (level, []header) { return anyone, []header{r.logIn(), r.origin(), bearer("x")} },
	}
	for _, route := range routes {
		for name, visitor := range visitors {
			has, headers := visitor()
			body := ""
			if route.takesBody {
				body = "{}"
			}
			got := r.ask(route.method, placeholders.Replace(route.path), body, headers...)
			switch {
			case route.who == anyone:
				if got.status == http.StatusForbidden || got.status == http.StatusUnauthorized && route.method == get {
					t.Errorf("%s as %s: status %d", route.pattern(), name, got.status)
				}
			case has == anyone:
				got.require(http.StatusUnauthorized, `"error":"unauthorized"`)
				if got.header.Get("WWW-Authenticate") != "Bearer" {
					t.Errorf("%s as %s: no WWW-Authenticate", route.pattern(), name)
				}
			case (has == device || route.who == device) && has != route.who, has < route.who:
				got.require(http.StatusForbidden, `"error":"forbidden"`)
			case got.status == http.StatusUnauthorized || got.status == http.StatusForbidden || got.status >= 500:
				t.Errorf("%s as %s: status %d: %s", route.pattern(), name, got.status, got.body)
			}
		}
	}
}

func TestARouteMustSayWhoMayUseIt(t *testing.T) {
	r := newServer(t)
	for _, who := range []level{undecided, device + 1, -1} {
		if _, err := r.newMux([]route{{method: get, path: "/x", who: who}}); err == nil {
			t.Errorf("a route for level %d starts", who)
		}
	}
	for _, method := range []string{"GET", "HEAD", "PUT", "POST", "OPTIONS", "TRACE", "KNOTEN"} {
		for _, path := range []string{"/api/v2/nothing", "/api/v3/notes", "/api/v2/sync", "/api", "/favicon.ico", "/notes/x/y", "/login/x", "/assets/", "/api/v2/notes/x/y/z"} {
			r.ask(method, path, "").require(http.StatusNotFound)
		}
	}
	r.ask("PUT", "/api/v2/notes", "").require(http.StatusNotFound, "no such call")
}

// A program for knoten 1 must not take a note for missing. The answer is the same for everyone, whatever the address names.
func TestTheAddressesOfVersion1(t *testing.T) {
	r := newServer(t, withPages)
	hidden := r.create("Secret", "x", true)
	callers := map[string][]header{"a stranger": nil, "an agent": {r.token("helper", notes.WriteAccess)}, "a device": {r.device("laptop")}, "the owner": {r.logIn(), r.origin()}}
	const want = `{"error":"old_address","message":"the calls of this server are at /api/v2 now. A device with knoten 1 must be updated before it can connect"}`
	requireOld := func(method, path string) {
		t.Helper()
		for name, headers := range callers {
			if got := r.ask(method, path, "", headers...).require(http.StatusGone); strings.TrimSpace(got.body) != want {
				t.Errorf("%s %s as %s: %s", method, path, name, got.body)
			}
		}
	}
	for _, route := range routes {
		if old, isMoved := strings.CutPrefix(route.path, "/api/v2/"); isMoved {
			requireOld(route.method, "/api/v1/"+strings.NewReplacer("{id}", hidden.ID, "{revision}", hidden.RevisionID).Replace(old))
		}
	}
	requireOld("GET", "/api/v1/notes/"+noID)
	requireOld("POST", "/api/v1/sync")
	r.ask("HEAD", "/api/v1/notes", "").require(http.StatusGone)
}

// The answers for agents are compared with those of a vault that never had a hidden note.
func TestAgentsNeverLearnOfHiddenNotes(t *testing.T) {
	folder := t.TempDir()
	base := newServer(t)
	tree := base.create("Tree", "See [[Leaf]], [[Secret]] and [[Nowhere]] #wood", false)
	leaf := base.create("Leaf", "Green #wood", false)
	base.attach("open.txt", "text/plain", "open")
	without := filepath.Join(folder, "without.db")
	if err := base.Store.Backup(t.Context(), without); err != nil {
		t.Fatal(err)
	}
	hidden := base.create("Secret", "Sees [[Tree]] #classified", true)
	twin := base.create("Leaf twin", "x", true)
	trashed := base.create("Buried", "x", true)
	if _, err := base.Notes.Delete(t.Context(), notes.Owner(), trashed.ID, trashed.RevisionID); err != nil {
		t.Fatal(err)
	}
	file := base.attach("secret.txt", "text/plain", "hidden content")
	other := serve(t, base.key, openStore(t, without, base.key, store.Open))
	typed := func(title, kind, properties string) notes.Note {
		parsed, err := notes.ParseProperties([]byte(properties))
		check(t, parsed, err)
		note, err := base.Notes.Create(t.Context(), notes.Owner(), notes.Content{Title: title, Kind: kind, Properties: parsed}, true)
		return check(t, note, err)
	}
	typed("Secret person", notes.KindEntity, `{"type":"person"}`)
	typed("Secret book", notes.KindSource, `{"type":"book","authors":"[[Secret person]]","date":"2023-05-14"}`)
	typed("2027-01-02", notes.KindNote, `{"type":"journal","date":"2027-01-02"}`)
	misfit := typed("Secret literature", notes.KindLiterature, `{"source":"[[Secret book]]"}`)
	base.execute(`UPDATE notes SET properties = '{"source":"[[Nothing]]"}' WHERE id = '` + misfit.ID + `'`)
	holder := base.create("Holder", "[x](attachment:"+file.Hash+")", true)

	ids := []string{tree.ID, leaf.ID, hidden.ID, twin.ID, trashed.ID, holder.ID, noID}
	paths := []string{"/api/v2/notes", "/api/v2/notes?limit=1", "/api/v2/notes?tag=classified", "/api/v2/notes?title=Secret", "/api/v2/notes?title=Secre", "/api/v2/notes?title=Buried", "/api/v2/resolve?title=Secret", "/api/v2/resolve?title=Buried", "/api/v2/resolve?title=Tree",
		"/api/v2/search?q=sees", "/api/v2/search?q=secret", "/api/v2/tags", "/api/v2/kinds", "/api/v2/unresolved", "/api/v2/duplicates", "/api/v2/trash", "/api/v2/inbox",
		"/api/v2/attachments/" + file.Hash, "/api/v2/attachments/" + file.Hash + "/content",
		"/api/v2/schema", "/api/v2/problems", "/api/v2/notes?type=person", "/api/v2/notes?type=book&kind=source", "/api/v2/notes?order=created&property=date=2023", "/api/v2/notes?property=authors=Secret+person",
		"/api/v2/search?q=secret&type=book", "/api/v2/search?q=secret&property=date=2023", "/api/v2/schema/revisions"}
	for _, id := range ids {
		for _, end := range []string{"", "/links", "/backlinks", "/graph?depth=3", "/revisions"} {
			paths = append(paths, "/api/v2/notes/"+id+end)
		}
	}
	for _, note := range []notes.Note{tree, hidden, twin, trashed} {
		paths = append(paths, "/api/v2/revisions/"+note.RevisionID)
	}
	compare := func(method, path, body string, tokens [2]header) {
		t.Helper()
		with, without := base.ask(method, path, body, tokens[0]), other.ask(method, path, body, tokens[1])
		if with.status != without.status || with.body != without.body {
			t.Errorf("%s %s %s:\nwith hidden notes    %d %s\nwithout hidden notes %d %s", method, path, body, with.status, with.body, without.status, without.body)
		}
	}
	for _, level := range []notes.Access{notes.ReadAccess, notes.WriteAccess} {
		tokens := [2]header{base.token(level.String(), level), other.token(level.String(), level)}
		for _, path := range paths {
			compare("GET", path, "", tokens)
		}
		// Without these types and with a new requirement, the hidden notes would be wrong.
		withoutTypes := `{"schema":{"today":null,"kinds":[{"kind":"source","types":[{"type":"web","requires":["date"]}]}],"properties":{}}}`
		compare("POST", "/api/v2/schema/check", withoutTypes, tokens)
		if level != notes.WriteAccess {
			continue
		}
		for _, note := range []notes.Note{hidden, trashed, holder} {
			at := "/api/v2/notes/" + note.ID
			compare("PATCH", at, inJSON(map[string]string{"from": note.RevisionID, "body": "y"}), tokens)
			compare("PATCH", at, `{"from":"OLD","body":"y"}`, tokens)
			compare("DELETE", at, "", tokens)
			compare("DELETE", at+"?from=OLD", "", tokens)
			compare("POST", at+"/append", `{"body":"y"}`, tokens)
			compare("POST", at+"/restore", "", tokens)
			compare("POST", at+"/revert", inJSON(map[string]string{"revision": note.RevisionID}), tokens)
			compare("POST", at+"/unhide", "", tokens)
			compare("POST", "/api/v2/notes/"+tree.ID+"/revert", inJSON(map[string]string{"revision": note.RevisionID}), tokens)
		}
		compare("PATCH", "/api/v2/notes/"+tree.ID, inJSON(map[string]string{"from": tree.RevisionID, "body": "attachment:" + file.Hash}), tokens)
	}
	for position, database := range []*running{base, other} { // An agent gets a note of the day of its own. Its id differs, so this is not compared.
		got := database.ask("POST", "/api/v2/today", `{"day":"2027-01-02"}`, database.token("today", notes.AppendAccess)).require(http.StatusOK, `"changed":true`, `"hidden":false`)
		if got.text("title") != "2027-01-02" {
			t.Errorf("server %d: got %s", position, got.body)
		}
	}
	// The owner sees them, so the comparison above means something.
	base.asOwner("GET", "/api/v2/problems", "").require(http.StatusOK, "Secret literature", `"total":1`)
	other.asOwner("GET", "/api/v2/problems", "").require(http.StatusOK, `"total":0`)
	base.asOwner("GET", "/api/v2/notes?type=book", "").require(http.StatusOK, `"total":1`)
	base.asOwner("GET", "/api/v2/notes/"+hidden.ID, "").require(http.StatusOK, "classified")
	other.asOwner("GET", "/api/v2/notes/"+hidden.ID, "").require(http.StatusNotFound)
	base.asOwner("GET", "/api/v2/attachments/"+file.Hash+"/content", "").require(http.StatusOK, "hidden content")
}

func TestSessionsAndLinks(t *testing.T) {
	r := newServer(t)
	link := strings.TrimPrefix(r.LoginLink, r.URL())
	r.ask("GET", "/login", "").require(http.StatusOK, "make web")
	r.ask("HEAD", link, "").require(http.StatusBadRequest) // A program that looks at links must not use it up.
	first := r.ask("GET", link, "").require(http.StatusSeeOther)
	if first.header.Get("Location") != "/" {
		t.Errorf("sent to %q", first.header.Get("Location"))
	}
	cookie := first.header.Get("Set-Cookie")
	for _, part := range []string{"knoten-", "; Path=/", "; HttpOnly", "; SameSite=Strict", "; Expires="} {
		if !strings.Contains(cookie, part) {
			t.Errorf("%q is not in the cookie %s", part, cookie)
		}
	}
	if strings.Contains(cookie, "Secure") || strings.Contains(cookie, "Domain") {
		t.Errorf("got the cookie %s", cookie)
	}
	r.ask("GET", link, "").require(http.StatusUnauthorized, "does not work")

	session := cookieOf(first)
	r.ask("GET", "/api/v2/me", "", session).require(http.StatusOK, `"agent":null`, `"access":"owner"`)
	r.ask("GET", "/api/v2/me", "", header(strings.Replace(string(session), "Cookie: ", "Cookie: "+r.site.cookieName+"=old; ", 1))).require(http.StatusOK)
	second := r.logIn()
	list := r.ask("GET", "/api/v2/sessions", "", second).require(http.StatusOK, `"total":2`)
	if list.text("data.0.current") == list.text("data.1.current") {
		t.Errorf("one of them is the current one: %s", list.body)
	}
	for position := range 2 {
		if id := list.text(fmt.Sprintf("data.%d.id", position)); list.text(fmt.Sprintf("data.%d.current", position)) == "false" {
			ended := r.ask("DELETE", "/api/v2/sessions/"+id, "", second, r.origin()).require(http.StatusOK)
			if ended.header.Get("Set-Cookie") != "" {
				t.Error("ending another session removes the cookie of this one")
			}
		}
	}
	r.ask("GET", "/api/v2/me", "", session).require(http.StatusUnauthorized)
	gone := r.ask("DELETE", "/api/v2/sessions", "", second, r.origin()).require(http.StatusOK)
	if !strings.Contains(gone.header.Get("Set-Cookie"), "Max-Age=0") {
		t.Errorf("the cookie stays: %s", gone.header.Get("Set-Cookie"))
	}
	r.ask("GET", "/api/v2/me", "", second).require(http.StatusUnauthorized)
}

func TestPasswordLogin(t *testing.T) {
	r := newServer(t, public)
	if r.LoginLink != "" || r.URL() != "https://notes.example.org" {
		t.Errorf("a server for others has the link %q and the address %s", r.LoginLink, r.URL())
	}
	body := inJSON(map[string]string{"password": ownerPassword})
	logIn := func(headers ...header) response {
		return r.ask("POST", "/api/v2/login", body, append(headers, r.host())...)
	}
	logIn().require(http.StatusUnauthorized, "none is set")
	if err := r.Access.SetPassword(t.Context(), notes.Owner(), ownerPassword); err != nil {
		t.Fatal(err)
	}
	cookie := logIn().require(http.StatusOK, `"login":"password"`, `"current":true`).header.Get("Set-Cookie")
	if !strings.HasPrefix(cookie, "__Host-knoten=") || !strings.Contains(cookie, "; Secure") {
		t.Errorf("got the cookie %s", cookie)
	}
	r.ask("POST", "/api/v2/login", `{"password":"wrong"}`, r.host()).require(http.StatusUnauthorized)
	r.ask("POST", "/api/v2/login?password=x", "{}", r.host()).require(http.StatusBadRequest)
	// Another site must not log the visitor in either.
	logIn("Origin: https://evil.example").require(http.StatusForbidden)
	logIn("Sec-Fetch-Site: cross-site").require(http.StatusForbidden)
	session := cookieOf(logIn())
	if err := r.Access.SetPassword(t.Context(), notes.Owner(), ownerPassword+"!"); err != nil {
		t.Fatal(err)
	}
	r.ask("GET", "/api/v2/me", "", session, r.host()).require(http.StatusUnauthorized)
}

func TestTokensOverHTTP(t *testing.T) {
	r := newServer(t)
	made := r.asOwner("POST", "/api/v2/tokens", `{"name":"helper","access":"append","expires":"2099-01-31T00:00:00Z"}`).require(http.StatusOK, `"expires":"2099-01-31T00:00:00.000Z"`)
	helper := bearer(made.text("token"))
	r.ask("GET", "/api/v2/me", "", helper).require(http.StatusOK, `"agent":"helper"`, `"access":"append"`)
	created := r.ask("POST", "/api/v2/notes", `{"title":"From an agent"}`, helper).require(http.StatusOK)
	r.asOwner("GET", "/api/v2/notes/"+created.text("id")+"/revisions", "").require(http.StatusOK, `"author":"agent:helper"`)
	r.asOwner("POST", "/api/v2/tokens", `{"name":"helper","access":"read"}`).require(http.StatusConflict, `"error":"exists"`)
	r.asOwner("POST", "/api/v2/tokens", `{"name":"other","access":"owner"}`).require(http.StatusBadRequest, `"error":"invalid"`)
	r.asOwner("POST", "/api/v2/tokens", `{"name":"other","access":"read","expires":"2001-01-31T00:00:00Z"}`).require(http.StatusBadRequest)
	list := r.asOwner("GET", "/api/v2/tokens", "").require(http.StatusOK, `"total":1`)
	if strings.Contains(list.body, "knoten_") {
		t.Errorf("the list shows a token: %s", list.body)
	}
	r.asOwner("POST", "/api/v2/tokens/revoke", `{"name":"helper"}`).require(http.StatusOK)
	r.ask("GET", "/api/v2/me", "", helper).require(http.StatusUnauthorized)
	r.asOwner("POST", "/api/v2/tokens/revoke", `{"name":"nobody"}`).require(http.StatusNotFound)
	r.stop() // Waits until the use of the token is recorded.
	tokens, err := r.Access.Tokens(t.Context(), notes.Owner())
	if err != nil || len(tokens) != 1 || time.Since(tokens[0].LastUsed) > 2*time.Hour {
		t.Errorf("got %+v, %v", tokens, err)
	}
}

func TestTokensInAddressesAreRefused(t *testing.T) {
	r := newServer(t)
	secret := strings.TrimPrefix(string(r.token("helper", notes.ReadAccess)), "Authorization: Bearer ")
	escaped := strings.Replace(secret, "knoten_", "%6bnoten%5F", 1)
	for _, path := range []string{"/api/v2/notes?token=" + secret, "/api/v2/search?q=" + escaped, "/api/v2/notes/" + secret, "/api/v2/notes/" + escaped, "/" + secret, "/healthz?" + secret, "/api/v2/search?q=%zz" + secret} {
		got := r.ask("GET", path, "", bearer(secret)).require(http.StatusBadRequest, "Revoke this one")
		if strings.Contains(got.body, secret[7:]) {
			t.Errorf("the answer repeats the token: %s", got.body)
		}
	}
}

func TestOtherSitesAreRefused(t *testing.T) {
	r := newServer(t)
	session := r.logIn()
	helper := r.token("helper", notes.WriteAccess)
	port := r.Address()[strings.LastIndex(r.Address(), ":"):]
	for _, host := range []string{"127.0.0.1" + port, "localhost" + port, "LOCALHOST" + port, "[::1]" + port} {
		r.ask("GET", "/healthz", "", header("Host: "+host)).require(http.StatusOK)
	}
	for _, host := range []string{"evil.example", "evil.example" + port, "127.0.0.1", "127.0.0.1:1", "localhost.evil.example" + port, "notes.example.org"} {
		r.ask("GET", "/api/v2/notes", "", header("Host: "+host), session).require(http.StatusBadRequest, "another name")
	}
	create := func(status int, headers ...header) {
		t.Helper()
		got := r.ask("POST", "/api/v2/notes", inJSON(map[string]string{"title": fmt.Sprint("Note ", time.Now().UnixNano())}), headers...).require(status)
		for name := range got.header {
			if strings.HasPrefix(name, "Access-Control-") {
				t.Errorf("the header %s lets other sites in", name)
			}
		}
	}
	create(http.StatusOK, session, r.origin())
	create(http.StatusOK, session, "Sec-Fetch-Site: same-origin")
	create(http.StatusForbidden, session)
	create(http.StatusForbidden, session, "Origin: null")
	create(http.StatusForbidden, session, "Origin: https://evil.example")
	create(http.StatusForbidden, session, "Origin: http://127.0.0.1:1")
	create(http.StatusForbidden, session, "Sec-Fetch-Site: cross-site")
	create(http.StatusForbidden, session, "Sec-Fetch-Site: same-site")
	create(http.StatusForbidden, session, r.origin(), "Sec-Fetch-Site: cross-site", "Origin: https://evil.example")
	create(http.StatusOK, helper)
	create(http.StatusForbidden, helper, "Origin: https://evil.example")
	r.ask("OPTIONS", "/api/v2/notes", "", "Origin: https://evil.example", "Access-Control-Request-Method: POST").require(http.StatusNotFound)
	// The types that a form of another site can send.
	for _, mediaType := range []string{"text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x", ""} {
		r.ask("POST", "/api/v2/notes", `{"title":"Form"}`, helper, header("Content-Type: "+mediaType)).require(http.StatusBadRequest, "application/json")
	}
}

func TestPublicHost(t *testing.T) {
	r := newServer(t, public)
	for host, status := range map[string]int{"notes.example.org": 200, "NOTES.example.org": 200, "notes.example.org:443": 200, r.Address(): 200, "notes.example.org:8443": 400,
		"notes.example.org.evil.example": 400, "example.org": 400} {
		r.ask("GET", "/healthz", "", header("Host: "+host)).require(status)
	}
}

func TestOptions(t *testing.T) {
	r := newServer(t)
	for _, test := range []struct{ listen, public, proxy, message string }{
		{"0.0.0.0:0", "", "", "HTTPS"},
		{":0", "", "", "HTTPS"},
		{"[::]:0", "", "", "HTTPS"},
		{"192.0.2.1:0", "", "", "HTTPS"},
		{"0.0.0.0:0", "http://notes.example.org", "", "https://"},
		{"0.0.0.0:0", "http://localhost", "", "https://"},
		{"127.0.0.1:0", "http://notes.example.org", "", "https://"},
		{"127.0.0.1:0", "notes.example.org", "", "--public-url"},
		{"127.0.0.1:0", "ftp://notes.example.org", "", "--public-url"},
		{"127.0.0.1:0", "https://notes.example.org/knoten", "", "without a path"},
		{"127.0.0.1:0", "https://a@notes.example.org", "", "--public-url"},
		{"127.0.0.1:0", "https://", "", "--public-url"},
		{"127.0.0.1", "", "", "not an address"},
		{"127.0.0.1:0", "", "proxy", "--trusted-proxy"},
		{"127.0.0.1:0", "", "fe80::1%eth0", "on every network"},
		{"127.0.0.1:0", "", "fe80::%eth0/64", "on every network"},
	} {
		options := r.Options
		options.Listen, options.PublicURL, options.TrustedProxy = test.listen, test.public, test.proxy
		_, err := Start(t.Context(), options)
		if err == nil || !strings.Contains(err.Error(), test.message) {
			t.Errorf("%+v: got %v", test, err)
		}
	}
	if _, err := Start(t.Context(), r.Options); err == nil || !strings.Contains(err.Error(), "another server") {
		t.Errorf("a second server: got %v", err)
	}
}

// Guessing from one address and from many is slowed down, and the owner can still log in from a known place.
func TestGuessingPasswords(t *testing.T) {
	r := newServer(t, public, func(s *settings) { s.options.TrustedProxy = "127.0.0.0/8" })
	if err := r.Access.SetPassword(t.Context(), notes.Owner(), ownerPassword); err != nil {
		t.Fatal(err)
	}
	try := func(password, from string) response {
		return r.ask("POST", "/api/v2/login", inJSON(map[string]string{"password": password}), r.host(), header("X-Forwarded-For: "+from))
	}
	home := "203.0.113.200"
	try(ownerPassword, home).require(http.StatusOK)
	refused := func(from string) response {
		t.Helper()
		for range r.passwords.perAddress.atOnce {
			try("a wrong password", from).require(http.StatusUnauthorized)
		}
		return try(ownerPassword, from).require(http.StatusTooManyRequests, "too_many_attempts")
	}
	if wait := refused("203.0.113.1").header.Get("Retry-After"); wait == "" || wait == "0" {
		t.Errorf("Retry-After is %q", wait)
	}
	try("a wrong password", "198.51.100.9, 203.0.113.1").require(http.StatusTooManyRequests) // An invented address before the real one.
	try("a wrong password", "2001:db8::1").require(http.StatusUnauthorized)
	for position := 2; position < 11; position++ { // Uses up what all addresses have together.
		try("a wrong password", fmt.Sprintf("2001:db8::%d", position))
	}
	try("a wrong password", "2001:db8::ffff").require(http.StatusTooManyRequests) // One visitor has a whole network.
	total := 0
	for position := range 100 {
		if try("a wrong password", fmt.Sprintf("192.0.2.%d", position)).status == http.StatusUnauthorized {
			total++
		}
	}
	if total > r.passwords.inTotal.atOnce {
		t.Errorf("%d guesses from many addresses were checked", total)
	}
	try("a wrong password", "198.51.100.1").require(http.StatusTooManyRequests)
	try(ownerPassword, home).require(http.StatusOK)
	r.passwords.now = func() time.Time { return time.Now().Add(time.Hour) }
	try(ownerPassword, "203.0.113.1").require(http.StatusOK) // Never for good.
}

func TestForwardedAddressNeedsATrustedProxy(t *testing.T) {
	r := newServer(t)
	for position := range r.passwords.perAddress.atOnce {
		r.ask("POST", "/api/v2/login", `{"password":"x"}`, header(fmt.Sprintf("X-Forwarded-For: 192.0.2.%d", position))).require(http.StatusUnauthorized)
	}
	r.ask("POST", "/api/v2/login", `{"password":"x"}`, "X-Forwarded-For: 192.0.2.99").require(http.StatusTooManyRequests)
}

func TestWarningsAboutAProxy(t *testing.T) {
	const untrusted, noPublicURL = "--trusted-proxy does not cover", "--public-url is not given"
	trust := func(proxy string) func(*settings) { return func(s *settings) { s.options.TrustedProxy = proxy } }
	nothing := func(*settings) {}
	for name, test := range map[string]struct {
		change   []func(*settings)
		headers  []header
		warnings []string
	}{
		"both options":              {[]func(*settings){public, trust("127.0.0.0/8")}, []header{"X-Forwarded-For: 192.0.2.1"}, nil},
		"no proxy named":            {[]func(*settings){public}, []header{"X-Forwarded-For: 192.0.2.1"}, []string{untrusted}},
		"another proxy named":       {[]func(*settings){public, trust("192.0.2.0/24")}, []header{"X-Forwarded-For: 192.0.2.1"}, []string{untrusted}},
		"no public address":         {[]func(*settings){trust("127.0.0.1")}, []header{"X-Forwarded-For: 192.0.2.1"}, []string{noPublicURL}},
		"no public address, a name": {[]func(*settings){trust("127.0.0.1")}, []header{"X-Forwarded-For: 192.0.2.1", "Host: notes.example.org"}, []string{noPublicURL}},
		"neither":                   {[]func(*settings){nothing}, []header{"X-Forwarded-For: 192.0.2.1"}, []string{untrusted, noPublicURL}},
		"no proxy":                  {[]func(*settings){nothing}, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			r := newServer(t, test.change...)
			for range 20 { // Any visitor can send the header, and must not fill the log.
				r.ask("GET", "/healthz", "", test.headers...)
			}
			log := r.log.String()
			for _, warning := range test.warnings {
				if strings.Count(log, warning) != 1 {
					t.Errorf("%q is %d times in the log:\n%s", warning, strings.Count(log, warning), log)
				}
			}
			if strings.Count(log, "level=WARN") != len(test.warnings) || strings.Contains(log, "192.0.2.") {
				t.Errorf("the log is\n%s", log)
			}
		})
	}
}

func TestOnlyAFewCookiesAreLookedUp(t *testing.T) {
	r := newServer(t)
	session := strings.TrimPrefix(string(r.logIn()), "Cookie: ")
	after := func(count int) header {
		return header("Cookie: " + strings.Repeat(r.site.cookieName+"=wrong; ", count) + session)
	}
	r.ask("GET", "/api/v2/me", "", after(mostSessionCookies-1)).require(http.StatusOK)
	r.ask("GET", "/api/v2/me", "", after(mostSessionCookies)).require(http.StatusUnauthorized)
}

// Each check of a password needs 64 MB. A login that waits for the database keeps its turn, so the others must wait too.
func TestOnePasswordIsCheckedAtATime(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.turn = 300 * time.Millisecond })
	if err := r.Access.SetPassword(t.Context(), notes.Owner(), ownerPassword); err != nil {
		t.Fatal(err)
	}
	const logins = 4
	answers := make(chan response, logins)
	busy := 0
	err := r.Store.Write(t.Context(), func(*sql.Tx) error {
		for range logins {
			go func() {
				answers <- r.ask("POST", "/api/v2/login", inJSON(map[string]string{"password": ownerPassword}))
			}()
		}
		for range logins - 1 {
			select {
			case answer := <-answers:
				answer.require(http.StatusServiceUnavailable, "busy with other requests")
				busy++
			case <-time.After(5 * time.Second):
			}
		}
		return nil
	})
	if err != nil || busy != logins-1 {
		t.Errorf("%d of %d logins waited for another one, %v", busy, logins, err)
	}
	for range logins - busy {
		(<-answers).require(http.StatusOK)
	}
}

func TestGuessingTokensAndLinks(t *testing.T) {
	r := newServer(t)
	good := r.token("helper", notes.ReadAccess)
	statuses := []int{}
	for range r.secrets.perAddress.atOnce + 1 {
		statuses = append(statuses, r.ask("GET", "/api/v2/me", "", bearer("knoten_"+strings.Repeat("B", 52))).status)
	}
	if statuses[0] != http.StatusUnauthorized || statuses[len(statuses)-1] != http.StatusTooManyRequests || !slices.IsSorted(statuses) {
		t.Errorf("got %v", statuses)
	}
	r.ask("GET", "/login?code=x", "").require(http.StatusTooManyRequests)
	r.ask("GET", "/api/v2/me", "", good).require(http.StatusOK) // The right one always works.
	r.ask("GET", strings.TrimPrefix(r.LoginLink, r.URL()), "").require(http.StatusSeeOther)
}

func TestAttemptsKeepLittleMemory(t *testing.T) {
	r := newServer(t, func(s *settings) { s.options.TrustedProxy = "127.0.0.1" })
	a := newAttempts(allowance{1, time.Minute}, allowance{1e9, time.Nanosecond})
	for position := range mostAddresses + 500 {
		request := r.request("GET", "/", "", header(fmt.Sprintf("X-Forwarded-For: 10.%d.%d.1", position/256, position%256)))
		request.RemoteAddr = "127.0.0.1:1"
		a.use(r.senderOf(request))
	}
	if len(a.addresses) > mostAddresses+1 {
		t.Errorf("%d addresses are kept", len(a.addresses))
	}
}
