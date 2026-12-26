package vault

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
)

// TestSpeed measures a larger number of notes. KNOTEN_VAULT_GATE=full makes it 5,000. It only fails if something takes far too long.
func TestSpeed(t *testing.T) {
	count := 300
	if os.Getenv("KNOTEN_VAULT_GATE") == "full" {
		count = 5000
	}
	source, folder := newNotebook(t), filepath.Join(t.TempDir(), "export")
	paragraph := strings.Repeat("Some invented words that fill a line of the note, with a #tag here.\n", 40)
	hashes := []string{}
	for number := range count / 50 {
		hashes = append(hashes, attach(t, source, fmt.Sprintf("file %d.bin", number), strings.Repeat(fmt.Sprintf("%8d", number), 25_000)))
	}
	ids := []string{}
	for number := range count {
		body := fmt.Sprintf("[[Note %d]] [[Note %d|text]] attachment:%s\n%s", (number*7)%count, (number*13)%count, hashes[number%len(hashes)], paragraph)
		ids = append(ids, createFull(t, source, notes.Content{Title: fmt.Sprint("Note ", number), Body: body, Properties: properties(t, `{"year":2026,"authors":["A B","C D"]}`)}, false).ID)
	}
	measure := func(name string, action func()) {
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		started := time.Now()
		action()
		taken := time.Since(started)
		runtime.ReadMemStats(&after)
		t.Logf("%-28s %8.0f ms, %4d MB allocated in total, %3d MB from the system", name, float64(taken.Microseconds())/1000, (after.TotalAlloc-before.TotalAlloc)>>20, after.Sys>>20)
		if taken > time.Duration(count)*50*time.Millisecond {
			t.Errorf("%s takes too long", name)
		}
	}
	measure("first export", func() { export(t, source, folder, ExportOptions{}) })
	measure("export without a change", func() { export(t, source, folder, ExportOptions{}) })
	edit(t, source, ids[count/2], notes.Change{Body: pointer("changed")})
	measure("export of one change", func() {
		if report := export(t, source, folder, ExportOptions{}); report.Written != 1 {
			t.Errorf("%+v", report)
		}
	})
	export, err := startExport(t.Context(), source, notes.Owner(), folder, ExportOptions{})
	must(t, export, err)
	measure("100 looks of a live folder", func() {
		for range 100 {
			if _, err := look(context.Background(), source, notes.Owner()); err != nil {
				t.Fatal(err)
			}
		}
	})
	edit(t, source, ids[count/3], notes.Change{Body: pointer("changed")})
	measure("one change of a live folder", func() {
		if report, err := export.pass(t.Context(), true); err != nil || report.Written != 1 {
			t.Errorf("%+v, %v", report, err)
		}
	})
	if err := export.folder.close(); err != nil {
		t.Fatal(err)
	}
	target := newNotebook(t)
	measure("import", func() {
		if report := importFolder(t, target, folder, ImportOptions{}); report.Notes.Verified != count {
			t.Errorf("%+v", report)
		}
	})
	measure("import again", func() {
		if report := importFolder(t, target, folder, ImportOptions{}); report.Notes.Present != count {
			t.Errorf("%+v", report)
		}
	})
}
