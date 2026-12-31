package server

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

func hashOf(content string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(content))) }

func sharedFile(name, content string) notes.SharedFile {
	return notes.SharedFile{Attachment: notes.Attachment{Hash: hashOf(content), Name: name, MediaType: "text/plain", Size: int64(len(content))}}
}

func fileBody(file notes.SharedFile, content string) string {
	return inJSON(exchange.NewSyncFile(file)) + "\n" + content
}

func (d *syncDevice) missingFiles(hashes []string) exchange.SyncMissing {
	d.Helper()
	var missing exchange.SyncMissing
	check(d.T, 0, d.call("POST", "files/missing", exchange.SyncMissingRequest{Hashes: hashes}, &missing))
	return missing
}

// sendFiles sends what the server lacks. A file that it does not take stops nothing else.
func (d *syncDevice) sendFiles() error {
	d.Helper()
	clear(d.unsentFiles)
	newest := int64(0)
	for after := ""; ; {
		if err := d.disturb(); err != nil {
			return err
		}
		page, err := d.FilesToSend(d.Context(), notes.Owner(), d.filesSentUntil, after, d.filePage)
		check(d.T, page, err)
		if after == "" {
			newest = page.Newest
		}
		if len(page.Hashes) == 0 {
			break
		}
		after = page.Hashes[len(page.Hashes)-1]
		for _, contentHash := range d.missingFiles(page.Hashes).Data {
			if err := d.disturb(); err != nil {
				return err
			}
			file, err := d.SharedFile(d.Context(), notes.Owner(), contentHash)
			check(d.T, file, err)
			var content bytes.Buffer
			read, err := d.ReadAttachment(d.Context(), notes.Owner(), contentHash, &content)
			check(d.T, read, err)
			d.calls["files"]++
			if got := d.server.ask("POST", "/api/v2/sync/files", fileBody(file, content.String()), d.login); got.status != http.StatusOK {
				d.unsentFiles[contentHash] = got.text("error")
			}
		}
	}
	if len(d.unsentFiles) == 0 {
		d.filesSentUntil = newest
	}
	return nil
}

// fetchFiles leaves out what the server lacks too.
func (d *syncDevice) fetchFiles() error {
	d.Helper()
	if err := d.disturb(); err != nil {
		return err
	}
	wanted, err := d.WantedFiles(d.Context(), notes.Owner(), "", notes.MaxPageSize)
	if len(check(d.T, wanted, err)) == 0 {
		return nil
	}
	missing := d.missingFiles(wanted).Data
	for _, contentHash := range wanted {
		if !slices.Contains(missing, contentHash) {
			check(d.T, 0, d.fetchFile(contentHash))
		}
	}
	return nil
}

func (d *syncDevice) fetchFile(contentHash string) error {
	d.Helper()
	d.calls["files/"]++
	answer, err := client.Do(d.server.request("GET", "/api/v2/sync/files/"+contentHash, "", d.login))
	check(d.T, 0, err)
	defer answer.Body.Close()
	if answer.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", answer.StatusCode)
	}
	body := bufio.NewReader(answer.Body)
	line, err := body.ReadBytes('\n')
	check(d.T, 0, err)
	var file exchange.SyncFile
	check(d.T, 0, json.Unmarshal(line, &file))
	if answer.ContentLength != int64(len(line))+file.Size {
		d.Errorf("the length is %d", answer.ContentLength)
	}
	_, err = d.ReceiveFile(d.Context(), notes.Owner(), file.Shared(), body)
	return err
}

func contentIn(t *testing.T, notebook *notes.Notebook, contentHash string) string {
	t.Helper()
	var content strings.Builder
	file, err := notebook.ReadAttachment(t.Context(), notes.Owner(), contentHash, &content)
	check(t, file, err)
	return content.String()
}

func (r *running) attachmentRows() (count int) {
	r.Helper()
	err := r.Store.Read(r.Context(), func(t *sql.Tx) error {
		return t.QueryRow(`SELECT (SELECT count(*) FROM attachments) + (SELECT count(*) FROM attachment_pieces)`).Scan(&count)
	})
	return check(r.T, count, err)
}

func (r *running) execute(statement string) {
	r.Helper()
	check(r.T, 0, r.Store.Write(r.Context(), func(t *sql.Tx) error { _, err := t.Exec(statement); return err }))
}

func TestDevicesExchangeFiles(t *testing.T) {
	r := newServer(t)
	laptop, tablet := r.syncDevice("laptop"), r.syncDevice("tablet")
	helper := r.token("helper", notes.WriteAccess)
	large := strings.Repeat("private-content ", 40_000) // Several pieces.
	contents := []string{"private-secret", large, ""}
	attach := func(notebook *notes.Notebook, content string) string {
		file, err := notebook.AddAttachment(t.Context(), notes.Owner(), "private-name.txt", "text/plain", strings.NewReader(content))
		return check(t, file, err).Hash
	}
	secret, err := laptop.Create(t.Context(), notes.Owner(), notes.Content{Title: "Secret", Body: "attachment:" + attach(laptop.Notebook, contents[0])}, true)
	check(t, secret, err)
	createIn(t, laptop.Notebook, "Large", "attachment:"+attach(laptop.Notebook, large)+" and attachment:"+attach(laptop.Notebook, ""))
	nowhere := createIn(t, laptop.Notebook, "Nowhere", "attachment:"+hashOf("nowhere"))
	laptop.sync()
	tablet.sync()
	r.requireSame(laptop, tablet)
	for _, notebook := range []*notes.Notebook{r.Notes, tablet.Notebook} {
		for _, content := range contents {
			if contentIn(t, notebook, hashOf(content)) != content {
				t.Errorf("%.20q came back different", content)
			}
		}
	}
	if laptop.calls["files"] != 3 || tablet.calls["files/"] != 3 || tablet.calls["files"] != 0 {
		t.Errorf("the calls were %v and %v", laptop.calls, tablet.calls)
	}

	// An agent sees the files of visible notes only, and is told what is missing only there.
	r.ask("GET", "/api/v2/attachments/"+hashOf(large), "", helper).require(http.StatusOK, "private-name.txt")
	r.ask("GET", "/api/v2/attachments/"+hashOf(contents[0]), "", helper).require(http.StatusNotFound, `"error":"not_found"`)
	r.ask("GET", "/api/v2/attachments/"+hashOf("nowhere")+"/content", "", helper).require(http.StatusNotFound, `"error":"content_missing"`)
	hidden := true
	changeIn(t, laptop.Notebook, nowhere.ID, notes.Change{Hidden: &hidden})
	laptop.sync()
	r.ask("GET", "/api/v2/attachments/"+hashOf("nowhere")+"/content", "", helper).require(http.StatusNotFound, `"error":"not_found"`)

	// A restored server has the notes but not the files. The device does not trust what it sent before.
	r.execute(`DELETE FROM attachments`)
	laptop.filesSentUntil = 0
	laptop.sync()
	if contentIn(t, r.Notes, hashOf(large)) != large || laptop.calls["files"] != 6 {
		t.Errorf("the calls were %v", laptop.calls)
	}

	// What hides a note is confirmed before its files are sent, and the round can stop in between.
	createHidden := func(content string) {
		note, err := laptop.Create(t.Context(), notes.Owner(), notes.Content{Title: content, Body: "attachment:" + attach(laptop.Notebook, content)}, true)
		check(t, note, err)
	}
	requireSent := func(content string) {
		t.Helper()
		if missing := laptop.missingFiles([]string{hashOf(content)}).Data; len(missing) > 0 {
			t.Errorf("%s: the file was not sent", content)
		}
	}
	createHidden("private-new-hidden")
	laptop.sync()
	requireSent("private-new-hidden")
	body := "attachment:" + attach(laptop.Notebook, "private-added-while-hiding")
	shown := createIn(t, laptop.Notebook, "Hidden later", "")
	laptop.sync()
	changeIn(t, laptop.Notebook, shown.ID, notes.Change{Hidden: &hidden, Body: &body})
	laptop.sync()
	requireSent("private-added-while-hiding")
	for content, isRestarted := range map[string]bool{"private-stopped": false, "private-restarted": true} {
		createHidden(content)
		isSent, err := laptop.sendAll(true)
		if !check(t, isSent, err) {
			t.Errorf("%s: the note was not sent", content)
		}
		if isRestarted {
			laptop.filesSentUntil = 0
		}
		laptop.sync()
		requireSent(content)
	}

	r.stop()
	for _, private := range []string{"private", hashOf(large), hashOf(contents[0]), hashOf("nowhere")} {
		if strings.Contains(r.log.String(), private) {
			t.Errorf("the log holds %q", private)
		}
	}
}

// Two devices change notes with files also in the middle of a round, and rounds stop. At the end no file may be missing anywhere. This
// fails with each of these seeds if a device goes on from its newest change after a round, instead of the one when it began to list the
// files.
func TestRandomFilesOfDevices(t *testing.T) {
	for _, seed := range []uint64{2, 6, 7} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			random := rand.New(rand.NewPCG(seed, 0))
			chance := func(oneIn int) bool { return random.IntN(oneIn) == 0 }
			r := newServer(t, func(s *settings) { s.options.MaxUpload = 1000 })
			devices := []*syncDevice{r.syncDevice("laptop"), r.syncDevice("tablet")}
			stopped := errors.New("stopped")
			ids, files := []string{}, 0
			write := func(d *syncDevice) {
				body, hidden := "", chance(2)
				if !chance(3) {
					content := fmt.Sprint("file ", files)
					if files++; chance(6) {
						content += strings.Repeat("x", 1000) // Sometimes too large for the server.
					}
					file, err := d.AddAttachment(t.Context(), notes.Owner(), "a.txt", "text/plain", strings.NewReader(content))
					body = "attachment:" + check(t, file, err).Hash
				}
				if len(ids) == 0 || chance(2) {
					note, err := d.Create(t.Context(), notes.Owner(), notes.Content{Title: fmt.Sprint("Note ", len(ids)), Body: body}, hidden)
					ids = append(ids, check(t, note, err).ID)
					return
				}
				id := ids[random.IntN(len(ids))]
				if _, err := d.Get(t.Context(), notes.Owner(), id); !errors.Is(err, notes.ErrNotFound) { // It can be on the other device only.
					changeIn(t, d.Notebook, id, notes.Change{Body: &body, Hidden: &hidden})
				}
			}
			for _, d := range devices {
				d.filePage = 2
				d.disturb = func() error {
					if chance(6) {
						write(d)
					}
					if chance(40) {
						return stopped
					}
					return nil
				}
			}
			for range 25 {
				d := devices[random.IntN(2)]
				write(d)
				if r.MaxUpload = 1000; chance(2) {
					r.MaxUpload = 10_000
				}
				if chance(15) {
					d.filesSentUntil = 0 // It was started again.
				}
				if _, err := d.round(); err != nil && err != stopped {
					t.Fatal(err)
				}
			}
			r.MaxUpload = 10_000
			for range 2 {
				for _, d := range devices {
					d.disturb = func() error { return nil }
					d.sync()
				}
			}
			r.requireSame(devices...)
			for name, notebook := range map[string]*notes.Notebook{"the server": r.Notes, "the laptop": devices[0].Notebook, "the tablet": devices[1].Notebook} {
				if missing, err := notebook.WantedFiles(t.Context(), notes.Owner(), "", notes.MaxPageSize); len(check(t, missing, err)) > 0 {
					t.Errorf("%s lacks %d of %d files", name, len(missing), files)
				}
			}
		})
	}
}

func TestFilesThatTheServerRefuses(t *testing.T) {
	r := newServer(t, func(s *settings) { s.options.MaxUpload = 1000 })
	laptop := r.syncDevice("laptop")
	good := sharedFile("a.txt", "content")
	longName := good
	longName.Name = strings.Repeat("n", notes.MaxNameSize+1)
	negative := good
	negative.Size = -5
	for name, test := range map[string]struct {
		body   string
		status int
		parts  []string
	}{
		"nothing":            {"", 400, []string{`"error":"usage"`}},
		"no content":         {inJSON(exchange.NewSyncFile(good)), 400, []string{`"error":"usage"`, "one line of JSON"}},
		"no JSON":            {"content\ncontent", 400, []string{`"error":"invalid"`, "first line"}},
		"an unknown field":   {`{"hash":"x","other":1}` + "\n", 400, []string{`"error":"invalid"`, "other"}},
		"no hash":            {"{}\n", 400, []string{`"error":"invalid"`, "not the hash"}},
		"a long line":        {strings.Repeat(" ", fileLineSize) + fileBody(good, "content"), 413, []string{`"error":"over_limit"`, "first line"}},
		"a long name":        {fileBody(longName, "content"), 413, []string{`"error":"over_limit"`}},
		"another content":    {fileBody(good, "Content"), 400, []string{`"error":"invalid"`, "does not match"}},
		"too much content":   {fileBody(good, "content!"), 400, []string{`"error":"invalid"`, "does not match"}},
		"too little content": {fileBody(good, "conten"), 400, []string{`"error":"invalid"`, "does not match"}},
		"a negative size":    {fileBody(negative, "content"), 400, []string{`"error":"invalid"`, "-5 bytes"}},
	} {
		got := r.ask("POST", "/api/v2/sync/files", test.body, laptop.login)
		if got.require(test.status, test.parts...); len(got.body) > 1000 || r.attachmentRows() != 0 {
			t.Errorf("%s: %d rows are left, and the answer is %.300s", name, r.attachmentRows(), got.body)
		}
	}
	many := make([]string, mostMissingFiles+1)
	r.ask("POST", "/api/v2/sync/files/missing", inJSON(exchange.SyncMissingRequest{Hashes: many}), laptop.login).require(413, "1000 files")
	r.ask("POST", "/api/v2/sync/files/missing", inJSON(exchange.SyncMissingRequest{Hashes: many[1:]}), laptop.login).require(400, `"error":"invalid"`)
	twice := inJSON(exchange.SyncMissingRequest{Hashes: []string{good.Hash, hashOf("other"), good.Hash}})
	r.ask("POST", "/api/v2/sync/files/missing", twice, laptop.login).require(200, `{"data":`+inJSON([]string{good.Hash, hashOf("other")})+`,`)
	r.ask("POST", "/api/v2/sync/files/missing", `{}`, laptop.login).require(200, `{"data":[],"max_size":1000}`)
	r.ask("GET", "/api/v2/sync/files/"+good.Hash, "", laptop.login).require(404, `"error":"not_found"`)

	// The answer comes although the content does not, and only this file stays behind.
	tooLarge := strings.Repeat("x", 1001)
	head := r.head("POST /api/v2/sync/files", laptop.login, "Content-Length: 5000000") + "\r\n"
	answer, err := http.ReadResponse(bufio.NewReader(r.connect(head+fileBody(sharedFile("large.txt", tooLarge), "")+"x")), nil)
	if err != nil || answer.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("a file that is too large: got %+v, %v", answer, err)
	}
	body := ""
	for _, content := range []string{tooLarge, strings.Repeat("x", 1000)} {
		file, err := laptop.AddAttachment(t.Context(), notes.Owner(), "x.txt", "", strings.NewReader(content))
		body += "attachment:" + check(t, file, err).Hash + "\n"
	}
	createIn(t, laptop.Notebook, "Both", body)
	laptop.sync()
	r.requireSame(laptop)
	if len(laptop.unsentFiles) != 1 || laptop.unsentFiles[hashOf(tooLarge)] != "over_limit" {
		t.Errorf("not sent: %v", laptop.unsentFiles)
	}
	contentIn(t, r.Notes, hashOf(tooLarge[1:]))
}

func TestFilesLeaveRoomOnTheDisk(t *testing.T) {
	r := newServer(t)
	laptop := r.syncDevice("laptop")
	if r.limits.freeSpaceForFiles <= r.limits.freeSpace {
		t.Error("files can take the place of notes")
	}
	body := fileBody(sharedFile("a.txt", "content"), "content")
	note := createIn(t, laptop.Notebook, "Note", "")
	usual := r.limits.freeSpaceForFiles
	r.limits.freeSpaceForFiles = 1 << 63
	r.ask("POST", "/api/v2/sync/files", body, laptop.login).require(http.StatusInsufficientStorage, `"error":"disk_full"`, "for this file")
	if rows := r.attachmentRows(); rows != 0 {
		t.Errorf("%d rows are left", rows)
	}
	r.ask("POST", "/api/v2/sync/push", inJSON(laptop.pushOf(note)), laptop.login).require(http.StatusOK, `"accepted":true`)
	r.limits.freeSpaceForFiles = usual

	// The announced size counts before any content comes.
	r.MaxUpload = 1 << 62
	announced := sharedFile("a.txt", "content")
	announced.Size = 1 << 60
	r.ask("POST", "/api/v2/sync/files", fileBody(announced, "content"), laptop.login).require(http.StatusInsufficientStorage)
	r.ask("POST", "/api/v2/sync/files", body, laptop.login).require(http.StatusOK)
}

// fillsTheDisk is a body after whose first bytes the server has no space left. The request itself changes that, so that nothing else reads
// the limit meanwhile.
type fillsTheDisk struct {
	io.ReadCloser
	server *Server
	left   int
}

func (b *fillsTheDisk) Read(buffer []byte) (int, error) {
	length, err := b.ReadCloser.Read(buffer)
	if b.left -= length; b.left < 0 {
		b.server.limits.freeSpaceForFiles = 1 << 63
	}
	return length, err
}

// The disk can fill up, and the device can be removed, while the content comes.
func TestAFileIsCheckedAgainWhileItComes(t *testing.T) {
	full, removed := errors.New("full"), errors.New("removed")
	checks := 0
	content := &checkedContent{source: iotest.OneByteReader(strings.NewReader("0123456789")), every: 3,
		mayGoOn:  func() error { checks++; return nil },
		mayStore: func() error { return removed }}
	if text, err := io.ReadAll(content); err != removed || string(text) != "0123456789" || checks != 3 {
		t.Errorf("got %q, %v after %d checks", text, err, checks)
	}
	content = &checkedContent{source: iotest.OneByteReader(strings.NewReader("0123456789")), every: 3,
		mayGoOn: func() error { return full }, mayStore: func() error { return nil }}
	if text, err := io.ReadAll(content); err != full || len(text) != 3 {
		t.Errorf("got %q, %v", text, err)
	}

	r := newServer(t)
	laptop := r.syncDevice("laptop")
	large := strings.Repeat("0123456789", 100_000)
	r.limits.spaceCheck = 1
	finish := r.slowRequest("/api/v2/sync/files", fileBody(sharedFile("a.txt", large), large), laptop.login)
	laptop.remove()
	finish().require(http.StatusUnauthorized, `"error":"unauthorized"`)
	if rows := r.attachmentRows(); rows != 0 {
		t.Errorf("%d rows are left", rows)
	}

	// A removed device is told before its file ends. Otherwise it could go on for an hour.
	body := fileBody(sharedFile("a.txt", large), large)
	most := len(body) - 1000
	phone := r.syncDevice("phone")
	unwanted := r.connect(r.head("POST /api/v2/sync/files", phone.login, header(fmt.Sprintf("Content-Length: %d", len(body)))) + "\r\n" + body[:most/2])
	r.eventually("a piece is stored", func() bool { return r.attachmentRows() > 1 })
	phone.remove()
	io.WriteString(unwanted, body[most/2:most])
	if answer, err := http.ReadResponse(bufio.NewReader(unwanted), nil); err != nil || answer.StatusCode != http.StatusUnauthorized {
		t.Errorf("a removed device that goes on: got %+v, %v", answer, err)
	}
	if rows := r.attachmentRows(); rows != 0 {
		t.Errorf("%d rows are left of a removed device", rows)
	}

	// Again without the end, because a file that is complete may be stored. The first half leaves more than net/http still reads after a
	// refusal: with less to come, it would wait for the end before it answers.
	r = newServer(t, func(s *settings) {
		s.limits.spaceCheck = 1
		s.routes = slices.Clone(routes)
		files := slices.IndexFunc(s.routes, func(one route) bool { return one.pattern() == "POST /api/v2/sync/files" })
		receive := s.routes[files].run
		s.routes[files].run = func(q *request) error {
			q.Body = &fillsTheDisk{q.Body, q.server, most / 2}
			return receive(q)
		}
	})
	coming := r.connect(r.head("POST /api/v2/sync/files", r.device("tablet"), header(fmt.Sprintf("Content-Length: %d", len(body)))) + "\r\n" + body[:most/2])
	r.eventually("a piece is stored", func() bool { return r.attachmentRows() > 1 })
	io.WriteString(coming, body[most/2:most])
	if answer, err := http.ReadResponse(bufio.NewReader(coming), nil); err != nil || answer.StatusCode != http.StatusInsufficientStorage {
		t.Errorf("a disk that fills up: got %+v, %v", answer, err)
	}
	if rows := r.attachmentRows(); rows != 0 {
		t.Errorf("%d rows are left on a full disk", rows)
	}
}

// A line that goes on for ever would keep the place of the device.
func TestASlowFileHasAnEnd(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.upload = 500 * time.Millisecond })
	content := strings.Repeat("0123456789", 100_000)
	body := fileBody(sharedFile("a.txt", content), content)
	slow := r.connect(r.head("POST /api/v2/sync/files", r.device("laptop"), header(fmt.Sprintf("Content-Length: %d", len(body)))) + "\r\n")
	go func() {
		for rest := body; rest != ""; rest = rest[min(len(rest), 20_000):] {
			if _, err := io.WriteString(slow, rest[:min(len(rest), 20_000)]); err != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	answer, err := http.ReadResponse(bufio.NewReader(slow), nil)
	if err != nil || answer.StatusCode != http.StatusBadRequest {
		t.Errorf("got %+v, %v", answer, err)
	}
	if rows := r.attachmentRows(); rows != 0 {
		t.Errorf("%d rows are left", rows)
	}
}

func TestFilesOnSlowLines(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.uploadPause = time.Second })
	laptop := r.device("laptop")
	content := strings.Repeat("0123456789", 60_000)
	body := fileBody(sharedFile("a.txt", content), content)
	start := r.head("POST /api/v2/sync/files", laptop, header(fmt.Sprintf("Content-Length: %d", len(body)))) + "\r\n" + body[:400_000]

	r.connect(start).Close()
	r.eventually("the cut file is in the log", func() bool { return strings.Contains(r.log.String(), "route=/api/v2/sync/files") })
	if rows := r.attachmentRows(); rows != 0 {
		t.Errorf("%d rows are left of a cut file", rows)
	}
	answer, err := http.ReadResponse(bufio.NewReader(r.connect(start)), nil)
	if err != nil || answer.StatusCode != http.StatusBadRequest {
		t.Errorf("a line that stops: got %+v, %v", answer, err)
	}
	if rows := r.attachmentRows(); rows != 0 {
		t.Errorf("%d rows are left of a file that stopped", rows)
	}
	slow := r.connect(start)
	for rest := body[400_000:]; rest != ""; {
		time.Sleep(r.limits.uploadPause / 5) // Longer in all than one pause may take.
		piece := rest[:min(len(rest), 40_000)]
		io.WriteString(slow, piece)
		rest = rest[len(piece):]
	}
	if answer, err := http.ReadResponse(bufio.NewReader(slow), nil); err != nil || answer.StatusCode != http.StatusOK {
		t.Errorf("a slow line: got %+v, %v", answer, err)
	}
}

func TestNobodyWaitsForAFile(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.turn, s.limits.fileTurn = 50*time.Millisecond, 50*time.Millisecond })
	laptop, tablet := r.syncDevice("laptop"), r.syncDevice("tablet")
	body := fileBody(sharedFile("a.txt", "content"), "content")
	finishes := []func() response{r.slowRequest("/api/v2/sync/files", body, laptop.login), r.slowRequest("/api/v2/sync/files", body, tablet.login)}
	r.ask("POST", "/api/v2/sync/files", body, laptop.login).require(http.StatusServiceUnavailable, `"error":"in_use"`) // One file of each device.
	for _, device := range []*syncDevice{laptop, tablet} {
		createIn(t, device.Notebook, "Note of the "+device.name, "")
		device.sync()
	}
	r.asOwner("POST", "/api/v2/notes", inJSON(map[string]string{"title": "Large", "body": strings.Repeat("wood ", 300_000)})).require(http.StatusOK)
	for _, finish := range finishes {
		finish().require(http.StatusOK)
	}
	if atWork := len(r.deviceFiles.Of("\x00"+r.devices()[0].ID)) + len(r.deviceFiles.Of("\x00"+r.devices()[1].ID)); atWork != 0 {
		t.Errorf("%d places are still taken", atWork)
	}
}

func TestNotesDoNotWaitForASlowDownload(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.turn = 50 * time.Millisecond })
	laptop := r.syncDevice("laptop")
	file := r.attach("large.bin", "", strings.Repeat("0123456789abcdef", 1<<20)) // More than the connection holds, so sending it waits.
	r.connect(r.head("GET /api/v2/sync/files/"+file.Hash, laptop.login) + "\r\n")
	name := "\x00" + r.devices()[0].ID
	r.eventually("the download has a place", func() bool { return len(r.deviceFiles.Of(name))+len(r.deviceCalls.Of(name)) > 0 })
	createIn(t, laptop.Notebook, "Note", "")
	laptop.sync()
	r.requireSame(laptop)
	if len(r.deviceFiles.Of(name)) != 1 {
		t.Error("the download has ended already")
	}
}

// A device never gets a damaged file in full, and the text before the content must not hide that.
func TestDamagedFilesDoNotReachDevices(t *testing.T) {
	r := newServer(t)
	laptop := r.syncDevice("laptop")
	small, large := r.attach("a.txt", "", "small"), r.attach("b.txt", "", strings.Repeat("0123456789", 100_000))
	r.execute(`UPDATE attachment_pieces SET bytes = CAST('x' || substr(bytes, 2) AS BLOB)`)
	r.ask("GET", "/api/v2/sync/files/"+small.Hash, "", laptop.login).require(http.StatusInternalServerError, `"error":"damaged"`, brokenMessage)
	if err := laptop.fetchFile(large.Hash); err == nil {
		t.Error("a damaged file was taken")
	}
	if missing, err := laptop.MissingFiles(t.Context(), notes.Owner(), []string{large.Hash}); err != nil || len(missing) != 1 {
		t.Errorf("a part of it was kept: %v, %v", missing, err)
	}
	head := r.ask("HEAD", "/api/v2/sync/files/"+small.Hash, "", laptop.login).require(http.StatusOK)
	if head.body != "" || head.header.Get("Content-Length") == "5" {
		t.Errorf("got %+v", head)
	}
}
