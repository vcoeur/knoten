package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

// schemaAs reads the schema as a page would, to send it back with changes.
func (r *running) schemaAs(login ...header) (schema exchange.Schema) {
	r.Helper()
	answer := r.ask("GET", "/api/v2/schema", "", login...).require(http.StatusOK)
	if err := json.Unmarshal([]byte(answer.body), &schema); err != nil {
		r.Fatal(err)
	}
	return schema
}

func (r *running) saveSchema(from string, schema exchange.Schema) response {
	r.Helper()
	return r.asOwner("PUT", "/api/v2/schema", inJSON(map[string]any{"from": from, "schema": schema}))
}

// typeIn returns a type of a kind, to change it.
func typeIn(schema exchange.Schema, kind, name string) *exchange.SchemaType {
	for _, one := range schema.Kinds {
		for position := range one.Types {
			if one.Kind == kind && one.Types[position].Type == name {
				return &one.Types[position]
			}
		}
	}
	panic("there is no such type")
}

func (r *running) createTyped(title, kind, properties string, isHidden bool) notes.Note {
	r.Helper()
	parsed, err := notes.ParseProperties([]byte(properties))
	check(r.T, parsed, err)
	note, err := r.Notes.Create(r.Context(), notes.Owner(), notes.Content{Title: title, Kind: kind, Properties: parsed}, isHidden)
	return check(r.T, note, err)
}

func (r *running) createBooks() {
	r.Helper()
	r.createTyped("Kim Scott", notes.KindEntity, `{"type":"person"}`, false)
	r.createTyped("Radical Candor", notes.KindSource, `{"type":"book","authors":"[[Kim Scott]]","date":"2017-03-14"}`, false)
	r.createTyped("Without a date", notes.KindSource, `{"type":"book","authors":"[[Kim Scott]]"}`, false)
	r.createTyped("Secret book", notes.KindSource, `{"type":"book","authors":"[[Kim Scott]]"}`, true)
}

func TestTheSchemaOfTheOwner(t *testing.T) {
	r := newServer(t)
	r.createBooks()
	owner := []header{r.logIn(), r.origin()}
	schema := r.schemaAs(owner...)
	first := schema.Revision
	r.saveSchema(first, schema).require(http.StatusOK, `"changed":false`, first)

	book := typeIn(schema, "source", "book")
	if *book.Notes != 3 {
		t.Errorf("the owner has %d books", *book.Notes)
	}
	book.Requires, book.Suggests = []string{"authors", "date"}, []string{"files"}
	checked := r.asOwner("POST", "/api/v2/schema/check?limit=1", inJSON(map[string]any{"schema": schema})).require(http.StatusOK, `"problems":[],"more_problems":0`, `"total":2`,
		`"title":"Secret book"`, `{"property":"date","reason":"missing","value":"","message":"date: it is required and missing"}`)
	if strings.Contains(checked.body, "Without a date") {
		t.Errorf("a page of one note has more: %s", checked.body)
	}
	if now := r.schemaAs(owner...); now.Revision != first {
		t.Error("a check has saved something")
	}
	second := r.saveSchema(first, schema).require(http.StatusOK, `"changed":true`).text("revision")
	r.saveSchema(first, schema).require(http.StatusConflict, `"error":"conflict"`, `"current_revision":"`+second+`"`)
	r.asOwner("GET", "/api/v2/problems?limit=1&offset=1", "").require(http.StatusOK, "Without a date", `"total":2`)

	// What is wrong is told in the same way by the test and by a save.
	schema.Kinds[2].Types = nil // The types of the kind note, which nobody has. "today" names one of them, and goes with it.
	book.Requires = []string{"nothing"}
	schema.Kinds[0].Types = append(schema.Kinds[0].Types, exchange.SchemaType{Type: "Book"})
	schema.Properties["date"] = exchange.SchemaProperty{Form: "text"}
	schema.Today = nil
	const wrong = `"property":"property date","reason":"reserved","value":"date","message":"property date, \"date\": knoten uses this property itself"`
	for _, answer := range []response{
		r.saveSchema(second, schema).require(http.StatusBadRequest, `"error":"invalid"`),
		r.asOwner("POST", "/api/v2/schema/check", inJSON(map[string]any{"schema": schema})).require(http.StatusOK),
	} {
		answer.require(answer.status, wrong, `"property":"type book","reason":"unknown_property","value":"nothing"`, `"reason":"similar_name"`)
	}
	empty := `{"today":null,"kinds":[],"properties":{}}`
	r.asOwner("PUT", "/api/v2/schema", `{"from":"`+second+`","schema":`+empty+`}`).require(http.StatusBadRequest, `"property":"type book","reason":"in_use"`)
	twice := `{"today":null,"kinds":[{"kind":"note","types":[{"type":"a"},{"type":"a"}]}],"properties":{}}`
	r.asOwner("PUT", "/api/v2/schema", `{"from":"`+second+`","schema":`+twice+`}`).require(http.StatusBadRequest, `"reason":"repeated"`, `"reason":"in_use"`)
	often := `{"today":null,"kinds":[{"kind":"note","types":[{"type":"a"}` + strings.Repeat(`,{"type":"a"}`, 150) + `]}],"properties":{}}`
	if refused := r.asOwner("PUT", "/api/v2/schema", `{"from":"`+second+`","schema":`+often+`}`).require(http.StatusBadRequest); strings.Count(refused.body, `"reason":"repeated"`) != 100 {
		t.Errorf("an error should list 100 problems: %s", refused.body)
	}
	r.asOwner("POST", "/api/v2/schema/check", `{"schema":`+twice+`}`).require(http.StatusOK, `"reason":"repeated"`, `"reason":"in_use"`)

	for _, sent := range []string{`{}`, `{"today":null,"kinds":[]}`, `{"today":null,"properties":{}}`, `{"today":null,"kinds":null,"properties":{}}`, `{"kinds":[],"properties":{}}`, `null`} {
		r.asOwner("POST", "/api/v2/schema/check", `{"schema":`+sent+`}`).require(http.StatusBadRequest, `"error":"usage"`)
		r.asOwner("PUT", "/api/v2/schema", `{"from":"`+second+`","schema":`+sent+`}`).require(http.StatusBadRequest, `"error":"usage"`)
	}
	r.asOwner("PUT", "/api/v2/schema", `{"schema":`+empty+`}`).require(http.StatusBadRequest, `"error":"usage"`, "from")
	r.asOwner("POST", "/api/v2/schema/check", `{"schema":{"today":null,"kinds":[{"kind":"note","colour":1}],"properties":{}}}`).require(http.StatusBadRequest, `"error":"invalid"`)
	r.asOwner("POST", "/api/v2/schema/check?limit=201", `{"schema":`+empty+`}`).require(http.StatusBadRequest, `"error":"usage"`)
	r.asOwner("POST", "/api/v2/schema/check", `{"schema":{"kinds":[],"properties":{},"today":"`+strings.Repeat("x", 1<<20)+`"}}`).require(http.StatusRequestEntityTooLarge, `"error":"over_limit"`)
	if now := r.schemaAs(owner...); now.Revision != second {
		t.Error("a refused schema was saved")
	}
}

func TestAPreviewCountsTheProblemsThatItDoesNotList(t *testing.T) {
	r := newServer(t)
	schema := r.schemaAs(r.logIn())
	unknown := make([]string, exchange.MostProblems+50)
	for number := range unknown {
		unknown[number] = fmt.Sprint("unknown ", number)
	}
	schema.Properties["about"] = exchange.SchemaProperty{Form: "link", To: &exchange.SchemaDestination{Kind: "entity", Types: unknown}}
	checked := r.asOwner("POST", "/api/v2/schema/check", inJSON(map[string]any{"schema": schema})).require(http.StatusOK, `"more_problems":50,`)
	if listed := strings.Count(checked.body, `"reason":"unknown_type"`); listed != exchange.MostProblems {
		t.Errorf("%d problems are listed", listed)
	}
}

// The pages find the field of a refused save by its property, so an error has it whole. In a list, there can be thousands.
func TestOnlyAnErrorHasLongNames(t *testing.T) {
	r := newServer(t)
	long := strings.Repeat("n", 900)
	schema := r.schemaAs(r.logIn())
	schema.Properties[long] = exchange.SchemaProperty{Form: long}
	refused := r.saveSchema(schema.Revision, schema).require(http.StatusBadRequest)
	checked := r.asOwner("POST", "/api/v2/schema/check", inJSON(map[string]any{"schema": schema})).require(http.StatusOK)
	if whole := "property " + long; refused.text("problems.0.property") != whole || refused.text("problems.0.value") != long || !strings.HasPrefix(refused.text("message"), "the rules for notes do not allow this: "+whole) {
		t.Errorf("an error has %s", refused.body)
	}
	property, value := ("property " + long)[:100]+"…", long[:100]+"…"
	checked.require(http.StatusOK, `{"property":"`+property+`","reason":"unknown_form","value":"`+value+`","message":"`+property+`, \"`+value+`\": there is no such form`)
}

// "today" is a part of the schema like the others, so leaving it out would change something without a word.
func TestTodayIsSentWithTheSchema(t *testing.T) {
	r := newServer(t)
	from := r.schemaAs(r.logIn()).Revision
	const rest = `"kinds":[{"kind":"note","types":[{"type":"day"}]}],"properties":{}`
	r.asOwner("PUT", "/api/v2/schema", `{"from":"`+from+`","schema":{`+rest+`}}`).require(http.StatusBadRequest, `"error":"usage"`, `\"today\"`)
	r.asOwner("PUT", "/api/v2/schema", `{"from":"`+from+`","schema":{"today":5,`+rest+`}}`).require(http.StatusBadRequest, `"error":"invalid"`, "today", "number")
	from = r.asOwner("PUT", "/api/v2/schema", `{"from":"`+from+`","schema":{"today":"day",`+rest+`}}`).require(http.StatusOK).text("revision")
	r.asOwner("GET", "/api/v2/schema", "").require(http.StatusOK, `"today":"day"`)
	r.asOwner("PUT", "/api/v2/schema", `{"from":"`+from+`","schema":{"today":null,`+rest+`}}`).require(http.StatusOK, `"changed":true`)
	r.asOwner("GET", "/api/v2/schema", "").require(http.StatusOK, `"today":null`)
}

// Agents can write notes that take long to count, and nobody can write without the schema.
func TestTheSchemaWithoutNumbers(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.agentSearch = 50 * time.Millisecond })
	agent := r.token("helper", notes.ReadAccess)
	r.schemaAs(agent) // So that the next call only has to count.
	err := r.Store.Write(t.Context(), func(transaction *sql.Tx) error {
		_, err := transaction.Exec(`WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 100)
			INSERT INTO notes (id, revision_id, hidden, created_at, updated_at, title, title_key, kind, aliases, properties, body)
			SELECT 'n' || x, (SELECT revision_id FROM notes LIMIT 1), 0, 1, 1, 't' || x, 't' || x, 'note', '[]',
				'{"many":[' || replace(hex(zeroblob(400000)), '00', '0,') || '0],"type":"idea"}', '' FROM c`)
		return err
	})
	check(t, 0, err)
	schema := r.schemaAs(agent)
	if idea := typeIn(schema, "note", "idea"); idea.Notes != nil || schema.Kinds[0].Notes != nil || schema.Revision == "" {
		t.Errorf("got %+v", schema)
	}
	if schema = r.schemaAs(r.logIn()); *typeIn(schema, "note", "idea").Notes != 100 {
		t.Errorf("the owner gets %+v", schema.Kinds[2])
	}
}

func TestTheSchemaForAgents(t *testing.T) {
	r := newServer(t)
	r.createBooks()
	for _, level := range []notes.Access{notes.ReadAccess, notes.AppendAccess, notes.WriteAccess} {
		agent := r.token(level.String(), level)
		schema := r.schemaAs(agent)
		book := typeIn(schema, "source", "book")
		if *book.Notes != 2 || *schema.Kinds[0].Notes != 2 {
			t.Errorf("%s sees %d books", level, *book.Notes)
		}
		book.Requires = append(book.Requires, "date")
		book.Suggests = nil
		body := inJSON(map[string]any{"schema": schema})
		r.ask("POST", "/api/v2/schema/check", body, agent).require(http.StatusOK, "Without a date", `"total":1`)
		for path, sent := range map[string]string{"/api/v2/schema/types/rename": `{"from":"` + schema.Revision + `","name":"book","new_name":"tome"}`,
			"/api/v2/schema/properties/rename": `{"from":"` + schema.Revision + `","name":"url","new_name":"address"}`} {
			r.ask("POST", path, sent, agent).require(http.StatusForbidden, `"error":"forbidden"`)
		}
		r.ask("PUT", "/api/v2/schema", inJSON(map[string]any{"from": schema.Revision, "schema": schema}), agent).require(http.StatusForbidden, `"error":"forbidden"`)
		if now := r.schemaAs(agent); now.Revision != schema.Revision {
			t.Errorf("%s has changed the schema", level)
		}
		invalid := r.ask("POST", "/api/v2/schema/check", `{"schema":{"today":null,"kinds":[{"kind":"note","types":[{"type":"x\u001b[2J\nname","requires":["`+strings.Repeat("y", 3000)+`"]}]}],"properties":{}}}`, agent)
		if invalid.require(http.StatusOK, `"reason":"bad_name"`, `"reason":"unknown_property"`); len(invalid.body) > 20_000 {
			t.Errorf("a hostile schema gives %d bytes", len(invalid.body))
		}
	}
}

func TestCheckingASchemaTakesATurn(t *testing.T) {
	const body = `{"schema":{"today":null,"kinds":[],"properties":{}}}`
	r := newServer(t, func(s *settings) { s.limits.turn = 20 * time.Millisecond })
	helper := r.token("helper", notes.ReadAccess)
	done, err := r.searches.Take(t.Context(), "other", 0)
	check(t, 0, err)
	r.ask("POST", "/api/v2/schema/check", body, helper).require(http.StatusServiceUnavailable, `"error":"in_use"`)
	r.asOwner("POST", "/api/v2/schema/check", body).require(http.StatusOK)
	done()
	r.ask("POST", "/api/v2/schema/check", body, helper).require(http.StatusOK)

	r = newServer(t, func(s *settings) { s.limits.agentSearch = 0 })
	r.ask("POST", "/api/v2/schema/check", body, r.token("helper", notes.ReadAccess)).require(http.StatusServiceUnavailable, `"error":"too_slow"`)
	r.asOwner("POST", "/api/v2/schema/check", body).require(http.StatusOK)
}

func TestRenamesInTheSchema(t *testing.T) {
	r := newServer(t)
	r.createBooks()
	from := r.schemaAs(r.logIn()).Revision
	rename := func(what, from, name, newName string) response {
		t.Helper()
		return r.asOwner("POST", "/api/v2/schema/"+what+"/rename", inJSON(map[string]string{"from": from, "name": name, "new_name": newName}))
	}
	rename("types", "", "book", "tome").require(http.StatusBadRequest, `"error":"usage"`)
	rename("types", from, "nothing", "tome").require(http.StatusBadRequest, `"property":"type nothing","reason":"unknown_type"`)
	rename("types", from, "book", "WEB").require(http.StatusBadRequest, `"reason":"similar_name"`)
	rename("properties", from, "date", "day").require(http.StatusBadRequest, `"reason":"reserved"`)
	rename("types", from, "book", "book").require(http.StatusOK, `"changed":false`, `"notes":0`)
	second := rename("types", from, "book", "tome").require(http.StatusOK, `"changed":true`, `"notes":3`).text("revision")
	rename("types", from, "web", "page").require(http.StatusConflict, second)
	rename("properties", second, "authors", "writers").require(http.StatusOK, `"notes":3`)
	r.asOwner("GET", "/api/v2/notes?type=tome&property=writers=kim+scott", "").require(http.StatusOK, `"total":3`)

	r.createTyped("Has both", notes.KindInbox, `{"writers":"a","pens":"b"}`, false)
	rename("properties", r.schemaAs(r.logIn()).Revision, "writers", "pens").require(http.StatusBadRequest, `"reason":"has_both","value":"Has both"`)
	rename("types", "OLD", strings.Repeat("x", 5000), "tome").require(http.StatusConflict)
}

// Another program has the lock for writing: a rename waits, then says so, and reading goes on.
func TestARenameWhileTheDatabaseIsLocked(t *testing.T) {
	r := newServer(t)
	r.createBooks()
	login := r.logIn()
	from := r.schemaAs(login).Revision
	other := openStore(t, storePath(t, r), r.key, store.Open)
	isHeld, release, ended := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		ended <- other.Write(t.Context(), func(*sql.Tx) error {
			close(isHeld)
			<-release
			return nil
		})
	}()
	<-isHeld
	body := `{"from":"` + from + `","name":"book","new_name":"tome"}`
	r.ask("POST", "/api/v2/schema/types/rename", body, login, r.origin()).require(http.StatusServiceUnavailable, `"error":"in_use"`, "another program")
	if now := r.schemaAs(login); now.Revision != from {
		t.Error("the schema has changed")
	}
	close(release)
	check(t, 0, <-ended)
	r.ask("POST", "/api/v2/schema/types/rename", body, login, r.origin()).require(http.StatusOK, `"notes":3`)
}

// A rename of many notes takes longer than other calls may. Here it is the other program that takes long.
func TestARenameMayTakeLong(t *testing.T) {
	const ordinary = time.Second
	r := newServer(t, func(s *settings) { s.limits.work = ordinary })
	r.createBooks()
	login := r.logIn()
	for what, names := range map[string]string{"types": `"name":"book","new_name":"tome"`, "properties": `"name":"authors","new_name":"writers"`} {
		from := r.schemaAs(login).Revision
		isHeld, ended := make(chan struct{}), make(chan error, 1)
		other := openStore(t, storePath(t, r), r.key, store.Open)
		go func() {
			ended <- other.Write(t.Context(), func(*sql.Tx) error {
				close(isHeld)
				time.Sleep(2 * ordinary)
				return nil
			})
		}()
		<-isHeld
		r.ask("POST", "/api/v2/schema/"+what+"/rename", `{"from":"`+from+`",`+names+`}`, login, r.origin()).require(http.StatusOK, `"notes":3`)
		check(t, 0, <-ended)
	}
}

// Two devices change one type. The server keeps its version, and a page can show both and save either.
func TestBothVersionsOfAConflictOfTheSchema(t *testing.T) {
	r := newServer(t)
	device := r.syncDevice("laptop")
	device.sync()
	describe := func(text string) func(notes.Schema) {
		return func(schema notes.Schema) {
			schema.Types["book"] = notes.TypeRule{Kind: notes.KindSource, MeantFor: text}
		}
	}
	changeSchema(t, r.Notes, describe("of the server"))
	changeSchema(t, device.Notebook, describe("of the device"))
	device.sync()

	open := r.asOwner("GET", "/api/v2/conflicts", "").require(http.StatusOK, `"kind":"schema"`, `"first":null`, `"total":1`)
	r.asOwner("GET", "/api/v2/conflicts?note="+notes.SchemaID, "").require(http.StatusOK, `"total":1`)
	kept := open.text("data.0.conflict.id")
	revision := r.asOwner("GET", "/api/v2/notes/"+kept, "").require(http.StatusOK).text("revision")
	version := r.asOwner("GET", "/api/v2/schema/revisions/"+strings.ToLower(revision), "").require(http.StatusOK, "of the device", `"notes":null`)
	current := r.asOwner("GET", "/api/v2/schema", "").require(http.StatusOK, "of the server")

	var chosen exchange.SchemaRevision
	check(t, 0, json.Unmarshal([]byte(version.body), &chosen))
	r.saveSchema(current.text("revision"), chosen.Schema).require(http.StatusOK, `"changed":true`)
	r.asOwner("DELETE", "/api/v2/notes/"+kept+"?from="+revision, "").require(http.StatusOK)
	r.requireConflicts("")
	r.asOwner("GET", "/api/v2/schema", "").require(http.StatusOK, "of the device")
	device.sync()
	r.requireSame(device)

	r.asOwner("GET", "/api/v2/schema/revisions?limit=1&offset=4", "").require(http.StatusOK, `"revision":"KNOTENSCHEMAFIRSTREVISION2"`, `"total":5`) // With those of both devices.
	r.asOwner("GET", "/api/v2/schema/revisions/"+r.create("Tree", "", false).RevisionID, "").require(http.StatusNotFound)
	for _, call := range []string{"revisions", "revisions/KNOTENSCHEMAFIRSTREVISION2"} {
		r.ask("GET", "/api/v2/schema/"+call, "", r.token("w"+fmt.Sprint(len(call)), notes.WriteAccess)).require(http.StatusForbidden)
	}
}

func TestFiltersOverHTTP(t *testing.T) {
	r := newServer(t)
	r.createBooks()
	agent := r.token("helper", notes.ReadAccess)
	for query, want := range map[string][2]int{ // For the owner, and for an agent.
		"type=book": {3, 2}, "type=BOOK&kind=source": {3, 2}, "type=person": {1, 1}, "type=book&kind=entity": {0, 0},
		"property=" + url.QueryEscape("authors=Kim Scott") + "&property=date%3D2017": {1, 1}, "property=date=2017&property=date=2018": {0, 0}, "property=type=book": {3, 2},
		"property=" + url.QueryEscape("x\x00\n' OR 1=1 --=\"]"): {0, 0}, "property=%ff=%ff": {0, 0}, "property=date=" + strings.Repeat("2", 2000): {0, 0},
	} {
		for _, path := range []string{"/api/v2/notes?", "/api/v2/notes?order=created&"} {
			r.asOwner("GET", path+query, "").require(http.StatusOK, fmt.Sprintf(`"total":%d}`, want[0]))
			r.ask("GET", path+query, "", agent).require(http.StatusOK, fmt.Sprintf(`"total":%d}`, want[1]))
		}
	}
	r.asOwner("GET", "/api/v2/search?q=candor&type=book&property=date=2017-03", "").require(http.StatusOK, "Radical Candor", `"total":1}`)
	for _, path := range []string{"/api/v2/notes?", "/api/v2/search?q=x&"} {
		for _, query := range []string{"property=date", "property=", "property=date=", "property=%3D2017", "property=a=b&property=c", "type=a&type=b", "Type=a"} {
			r.asOwner("GET", path+query, "").require(http.StatusBadRequest, `"error":"usage"`)
		}
		r.asOwner("GET", path+strings.Repeat("property=a=b&", notes.MaxFilterProperties+1), "").require(http.StatusRequestEntityTooLarge, `"error":"over_limit"`)
	}
}

func TestTodayOverHTTP(t *testing.T) {
	r := newServer(t)
	agent := r.token("helper", notes.AppendAccess)
	r.ask("POST", "/api/v2/today", `{"day":"2027-01-02"}`, r.token("reader", notes.ReadAccess)).require(http.StatusForbidden)
	made := r.ask("POST", "/api/v2/today", `{"day":"2027-01-02"}`, agent).require(http.StatusOK, `"title":"2027-01-02"`, `"kind":"note"`, `"changed":true`)
	again := r.asOwner("POST", "/api/v2/today", `{"day":"2027-01-02"}`).require(http.StatusOK, `"changed":false`)
	if made.text("id") != again.text("id") {
		t.Error("one day has two notes")
	}
	for _, day := range []string{"", "2027", "2027-02-30", "today", "2027-01-02T00:00:00Z", " 2027-01-02"} {
		r.asOwner("POST", "/api/v2/today", inJSON(map[string]string{"day": day})).require(http.StatusBadRequest, `"error":"usage"`)
	}
	changeSchema(t, r.Notes, func(schema notes.Schema) { delete(schema.Types, "idea") }) // Nobody has this type.
	r.delete(made.text("id"))
	revision := r.schemaAs(r.logIn()).Revision
	r.asOwner("POST", "/api/v2/schema/types/rename", `{"from":"`+revision+`","name":"journal","new_name":"diary"}`).require(http.StatusOK)
	r.asOwner("POST", "/api/v2/today", `{"day":"2027-01-03"}`).require(http.StatusOK, `"changed":true`)
	r.asOwner("GET", "/api/v2/notes?type=diary", "").require(http.StatusOK, "2027-01-03", `"total":1}`)
}

func TestTodayOfATypeThatRequiresMore(t *testing.T) {
	r := newServer(t)
	changeSchema(t, r.Notes, func(schema notes.Schema) {
		schema.Types["journal"] = notes.TypeRule{Kind: notes.KindNote, Requires: []string{"date", "rating"}}
	})
	r.asOwner("POST", "/api/v2/today", `{"day":"2027-01-02"}`).require(http.StatusBadRequest, `"error":"invalid"`, `"problems":[{"property":"rating","reason":"missing"`)
}

func TestTodayWithoutAType(t *testing.T) {
	r := newServer(t)
	changeSchema(t, r.Notes, func(schema notes.Schema) { delete(schema.Types, "journal") })
	r.asOwner("GET", "/api/v2/schema", "").require(http.StatusOK, `"today":null`)
	r.asOwner("POST", "/api/v2/today", `{"day":"2027-01-02"}`).require(http.StatusBadRequest, `"error":"invalid"`, "note of the day")
}
