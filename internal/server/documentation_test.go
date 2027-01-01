package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

const documentationPath = "../../docs/api.md"

var (
	callHeading  = regexp.MustCompile("(?m)^### `([A-Z]+) (\\S+)`$")
	neededAccess = regexp.MustCompile(`(?m)^Needs: \*\*(\w+)\*\*`)
	otherStatus  = regexp.MustCompile("Answers `(\\d+)`")
	exampleBlock = regexp.MustCompile("(?s)```http\n(.*?)\n```(?:\n+```(json|html)\n(.*?)\n```)?")
	// What differs each time: hashes and positions of revisions, ids, revisions, dates and tokens.
	randomParts  = regexp.MustCompile(`[A-Za-z0-9+/]{43}=|\b\d+-[0-9a-f]{16}\b|[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}|knoten_pair_[A-Z2-7]+|knoten_(device_)?[A-Z2-7]{52}|\b[0-9a-f]{32}\b|\b[A-Z2-7]{26}\b|\b[0-9A-Z]{26}\b|\d{4}-\d\d-\d\d(T[\d:.]+Z| \d{4})?`)
	milliseconds = regexp.MustCompile(`\b\d{13}\b`)
)

var levelNames = map[level]string{anyone: "nobody", reader: "read", appender: "append", writer: "write", owner: "owner", device: "device"}

// callSections returns what api.md says about each call, by method and path.
func callSections(t *testing.T) (sections map[string]string, all string) {
	t.Helper()
	content, err := os.ReadFile(documentationPath)
	if err != nil {
		t.Fatal(err)
	}
	all = strings.ReplaceAll(string(content), "\r\n", "\n")
	sections = map[string]string{}
	found := callHeading.FindAllStringSubmatchIndex(all, -1)
	for position, place := range found {
		end := len(all)
		if position+1 < len(found) {
			end = found[position+1][0]
		}
		sections[all[place[2]:place[3]]+" "+all[place[4]:place[5]]] = all[place[1]:end]
	}
	return sections, all
}

func TestEveryCallIsDocumented(t *testing.T) {
	sections, all := callSections(t)
	for _, route := range routes {
		name := strings.TrimSuffix(route.pattern(), "{$}")
		if isForPages(route) {
			if !strings.Contains(all, "| `"+strings.Replace(name, "...", "", 1)+"` |") {
				t.Errorf("api.md does not have %s in its table of web pages", name)
			}
			continue
		}
		section, isDocumented := sections[name]
		delete(sections, name)
		if !isDocumented {
			t.Errorf("api.md does not describe %s", name)
			continue
		}
		if needed := neededAccess.FindStringSubmatch(section); needed == nil || needed[1] != levelNames[route.who] {
			t.Errorf("%s: api.md says that it needs %q, but it needs %s", name, needed, levelNames[route.who])
		}
		for _, parameter := range route.query {
			if !strings.Contains(section, "`"+parameter+"`") {
				t.Errorf("%s: api.md does not describe the parameter %s", name, parameter)
			}
		}
	}
	for name := range sections {
		t.Errorf("api.md describes %s, which does not exist", name)
	}
}

// isForPages tells the routes that only a browser uses. What they send depends on the build of the pages.
func isForPages(route route) bool {
	return route.isPage || strings.HasPrefix(route.path, "/assets/") || strings.HasPrefix(route.path, "/static/")
}

// Each example is sent to a server with the same few notes, and its answer is compared with the one in api.md.
func TestExamplesInTheDocumentation(t *testing.T) {
	sections, _ := callSections(t)
	for name, section := range sections {
		for kind, key := range map[string]store.Key{"encrypted": store.GenerateKey(), "plain": {}} {
			t.Run(name+" "+kind, func(t *testing.T) { requireExample(t, name, section, key) })
		}
	}
}

func requireExample(t *testing.T, name, section string, key store.Key) {
	t.Helper()
	example := exampleBlock.FindStringSubmatch(section)
	if example == nil {
		t.Fatal("there is no example")
	}
	r, variables := newExampleServer(t, key)
	if name == "GET /api/v2/conflicts" { // Only here: it would appear in the lists of the other examples.
		r.conflict(r.syncDevice("tablet"), variables.Replace("$NOTE"), "An oak.", "An elm.")
	}
	if name == "GET /api/v2/problems" {
		changeSchema(t, r.Notes, func(schema notes.Schema) {
			schema.Types["topic"] = notes.TypeRule{Kind: notes.KindEntity, Requires: []string{"url"}}
		})
	}
	lines, body, _ := strings.Cut(variables.Replace(example[1]), "\n\n")
	head := strings.Split(lines, "\n")
	method, path, _ := strings.Cut(head[0], " ")
	if !matchesRoute(name, method, path) {
		t.Errorf("the example asks for %s %s", method, path)
	}
	time.Sleep(2 * time.Millisecond) // Logins of the same millisecond have no order, and the examples show this one first.
	headers := []header{r.logIn(), r.origin()}
	for _, line := range head[1:] {
		headers = append(headers, header(line))
	}
	body = strings.ReplaceAll(body, "$PAIRING", r.pairingSecret()) // Not earlier: logging in with a link ends the codes from before.
	wanted := http.StatusOK
	if other := otherStatus.FindStringSubmatch(section); other != nil {
		wanted, _ = strconv.Atoi(other[1])
	}
	if strings.HasPrefix(path, "/login?") { // Logging in for the example has replaced the link.
		code, _, err := r.Access.ReplaceLink(t.Context(), notes.Owner())
		if err != nil {
			t.Fatal(err)
		}
		path = "/login?code=" + code
	}
	got := r.ask(method, path, body, headers...).require(wanted)
	if documented := example[3]; !isSameAnswer(example[2], got.body, documented) {
		t.Errorf("the answer is\nACTUAL %s\nand api.md says\n%s", inJSON(got.body), documented)
	}
}

func exampleSyncState(isSyncing bool) exchange.SyncState {
	state := exchange.NewSyncState("needs_owner", "sync works, but some notes or files need the owner. `knoten sync` lists them")
	state.LastSuccess, state.Syncing = new(exchange.Moment(time.Now())), isSyncing
	state.Waiting = append(state.Waiting, exchange.SyncWaiting{File: new("8a1a2e2a9ab1c1ff3b0f1d5a3ed1d5f6cb0b7a4c0e7a4e6d3c1b9f8e7d6c5b4a"), ToServer: true,
		Error: new(exchange.KindOverLimit), Message: "the file is too large for the server", NeedsOwner: true})
	state.NeedOwner, state.HasSynced, state.NotesToSend = 1, true, 1
	state.Connection = &exchange.Connection{Address: "https://notes.example.org", Name: "laptop", DeviceID: "6LGSPR3Z2APHEJRNAHUY5SLJ4E"}
	return state
}

func newExampleServer(t *testing.T, key store.Key) (*running, *strings.Replacer) {
	t.Helper()
	isSyncing := false
	r := newServerWith(t, key, func(s *settings) {
		s.options.Database = "/srv/knoten/knoten.db"
		s.options.SyncNow = func() { isSyncing = true }
		s.options.SyncState = func(context.Context) (exchange.SyncState, error) { return exampleSyncState(isSyncing), nil }
	})
	schema := changeSchema(t, r.Notes, func(schema notes.Schema) { // A short one.
		const day, about = "What belongs to one day", "A subject that several notes are about"
		clear(schema.Types)
		schema.Types["book"] = notes.TypeRule{Kind: notes.KindSource, MeantFor: "A printed or electronic book", Requires: []string{"authors"}, Suggests: []string{"date"}}
		schema.Types["journal"] = notes.TypeRule{Kind: notes.KindNote, MeantFor: day, Requires: []string{"date"}}
		schema.Types["thing"] = notes.TypeRule{Kind: notes.KindEntity, Suggests: []string{"url"}}
		schema.Types["topic"] = notes.TypeRule{Kind: notes.KindEntity, MeantFor: about, Suggests: []string{"url"}}
		clear(schema.Properties)
		schema.Properties["authors"] = notes.PropertyRule{Form: notes.FormLink, Several: true, To: &notes.Destination{Kind: notes.KindEntity, Types: []string{"thing"}}}
		schema.Properties["url"] = notes.PropertyRule{Form: notes.FormURL}
	})
	thing, err := notes.ParseProperties([]byte(`{"type":"thing"}`))
	if err != nil {
		t.Fatal(err)
	}
	topic, err := notes.ParseProperties([]byte(typeOfExample))
	if err != nil {
		t.Fatal(err)
	}
	create := func(viewer notes.Viewer, content notes.Content, isHidden bool) notes.Note {
		t.Helper()
		note, err := r.Notes.Create(t.Context(), viewer, content, isHidden)
		if err != nil {
			t.Fatal(err)
		}
		return note
	}
	file := r.attach("leaf.txt", "text/plain", "Green\n")
	first := create(notes.Owner(), notes.Content{Title: "Tree", Kind: notes.KindEntity, Properties: topic, Body: "See [[Leaf]].", Aliases: []string{"Trees"}}, false)
	body := "See [[Leaf|leaves]] and [[Root]]. #wood"
	tree, err := r.Notes.Edit(t.Context(), notes.Owner(), first.ID, first.RevisionID, notes.Change{Body: &body})
	if err != nil {
		t.Fatal(err)
	}
	create(notes.Owner(), notes.Content{Title: "Leaf", Kind: notes.KindEntity, Properties: thing, Body: "[leaf.txt](attachment:" + file.Hash + ")"}, false)
	create(notes.Owner(), notes.Content{Title: "Twin", Kind: notes.KindEntity, Properties: thing}, true)
	create(notes.Agent("helper", notes.WriteAccess), notes.Content{Title: "Twin", Kind: notes.KindEntity, Properties: thing}, false)
	old := create(notes.Owner(), notes.Content{Title: "Old", Kind: notes.KindEntity, Properties: thing}, false)
	if _, err := r.Notes.Delete(t.Context(), notes.Owner(), old.ID, old.RevisionID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Notes.Capture(t.Context(), notes.Owner(), "Look at the oak", "Look at the oak"); err != nil {
		t.Fatal(err)
	}
	if err := r.Notes.Consult(t.Context(), notes.Owner(), tree.ID); err != nil {
		t.Fatal(err)
	}
	r.token("helper", notes.WriteAccess)
	laptop := strings.TrimPrefix(string(r.device("laptop")), string(bearer("")))
	if err := r.Access.SetPassword(t.Context(), notes.Owner(), ownerPassword); err != nil {
		t.Fatal(err)
	}
	r.logIn()
	sessions, err := r.Access.Sessions(t.Context(), notes.Owner())
	if err != nil {
		t.Fatal(err)
	}
	changes, err := r.Notes.Changes(t.Context(), notes.Owner(), notes.Position{}, notes.Position{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	created := fmt.Sprint(tree.Created.UnixMilli())
	return r, strings.NewReplacer("$SCHEMA", schema, "$PROOF", positionText(changes.Newest), "$CREATED", created, "$SUM", hashOfExample(tree, created), "$NOTE", tree.ID, "$REVISION", tree.RevisionID, "$EARLIER", first.RevisionID, "$TRASHED", old.ID, "$HASH", file.Hash,
		"$SESSION", sessions[0].ID, "$CODE", "code", "$LAPTOP", r.devices()[0].ID, "$DEVICE_TOKEN", laptop, "$PASSWORD", ownerPassword)
}

// changeSchema returns the new revision of the schema.
func changeSchema(t *testing.T, notebook *notes.Notebook, change func(notes.Schema)) string {
	t.Helper()
	schema, revision, err := notebook.Schema(t.Context(), notes.Owner())
	check(t, schema, err)
	change(schema)
	saved, err := notebook.SaveSchema(t.Context(), notes.Owner(), revision, schema)
	return check(t, saved, err)
}

const typeOfExample = `{"type":"topic"}`

// hashOfExample is for the revision in the example of a push. It follows docs/internals.md and not the program, as another device would.
func hashOfExample(note notes.Note, created string) string {
	sum := sha256.New()
	for _, field := range []string{"knoten revision 1", "NEWREVISIONNEWREVISIONNEWR", note.ID, note.RevisionID, "", "false", created, created, "owner",
		"Tree", "entity", "An oak.", typeOfExample, "false", "false", "1", "Trees"} {
		binary.Write(sum, binary.BigEndian, uint64(len(field)))
		io.WriteString(sum, field)
	}
	return base64.StdEncoding.EncodeToString(sum.Sum(nil))
}

func matchesRoute(name, method, path string) bool {
	path, _, _ = strings.Cut(path, "?")
	parts := strings.Split(method+" "+path, "/")
	wanted := strings.Split(name, "/")
	return slices.EqualFunc(parts, wanted, func(part, want string) bool { return part == want || strings.HasPrefix(want, "{") })
}

func isSameAnswer(kind, got, documented string) bool {
	if kind != "json" {
		return strings.TrimSpace(got) == strings.TrimSpace(documented)
	}
	var values [2]any
	for position, text := range []string{got, documented} {
		if json.Unmarshal([]byte(milliseconds.ReplaceAllString(randomParts.ReplaceAllString(text, "?"), "0")), &values[position]) != nil {
			return false
		}
	}
	return reflect.DeepEqual(values[0], values[1])
}

// onlyCommandLine are errors that cannot happen in a call, or only before the server listens, or on a device.
var onlyCommandLine = []string{exchange.KindAmbiguous, exchange.KindConfirmation, exchange.KindKey, exchange.KindFile,
	"no_database", "not_a_database", "restore_interrupted", "bad_changes", exchange.KindNotConnected, exchange.KindAlreadyConnected,
	exchange.KindWrongServer, exchange.KindServerFailed, exchange.KindUnreachable}

var reasonRow = regexp.MustCompile("(?m)^\\| `([a-z_]+)` \\| (?:Note|Schema|Note, schema) \\|")

// The table of reasons has those of the code, which are constants with a name of their own.
func TestReasonsAreDocumented(t *testing.T) {
	_, all := callSections(t)
	documented := []string{}
	for _, row := range reasonRow.FindAllStringSubmatch(all, -1) {
		documented = append(documented, row[1])
	}
	parsed, err := parser.ParseFile(token.NewFileSet(), "../notes/fit.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	inCode := []string{}
	ast.Inspect(parsed, func(node ast.Node) bool {
		if constant, isValue := node.(*ast.ValueSpec); isValue && strings.HasPrefix(constant.Names[0].Name, "Reason") {
			reason, err := strconv.Unquote(constant.Values[0].(*ast.BasicLit).Value)
			inCode = append(inCode, check(t, reason, err))
		}
		return true
	})
	if len(inCode) < 20 || !slices.Equal(documented, inCode) {
		t.Errorf("api.md has the reasons %v, and the code %v", documented, inCode)
	}
}

func TestErrorsAreDocumented(t *testing.T) {
	_, all := callSections(t)
	for _, kind := range exchange.ErrorKinds {
		row := fmt.Sprintf("| %d | `%s` |", kind.Status, kind.Name)
		if isDocumented := strings.Contains(all, row); isDocumented == slices.Contains(onlyCommandLine, kind.Name) {
			t.Errorf("the row %q in api.md: %v", row, isDocumented)
		}
	}
}
