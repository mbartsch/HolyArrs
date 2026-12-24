package database

import (
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// Data that ran this fork's step under a number upstream later took gets
// upstream's steps and keeps what the fork's step stored.
func TestBranchUpgradePartialTracks(t *testing.T) {
	real, err := fs.Sub(embedded, "migrations/main")
	if err != nil {
		t.Fatal(err)
	}
	built, err := loadMigrations(real)
	if err != nil {
		t.Fatal(err)
	}
	var own migration
	for _, m := range built {
		if strings.HasSuffix(m.name, "_partial_tracks.sql") {
			own = m
		}
	}
	file := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	upTo := func(last int) fstest.MapFS {
		src := fstest.MapFS{}
		for _, m := range built {
			if m.version <= last && m != own {
				src[m.name] = file(m.sql)
			}
		}
		return src
	}
	fork := upTo(240)
	fork["0241_partial_tracks.sql"] = file(own.sql)

	// start makes new data from src and returns a run of plan and migrate on it
	// that applies at most steps of the pending migrations.
	start := func(t *testing.T, src fs.FS) (*writer, func(fs.FS, int)) {
		dir := t.TempDir()
		path := filepath.Join(dir, "main.db")
		w, err := newWriter(path, 2000, time.Minute, false)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = w.close() })
		run := func(src fs.FS, steps int) {
			t.Helper()
			ms, cur, err := plan(w, src, "main")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := migrate(w, path, ms[:min(steps, len(ms))], cur, filepath.Join(dir, "backups"), "main", nil); err != nil {
				t.Fatal(err)
			}
		}
		run(src, len(built))
		return w, run
	}
	text := func(t *testing.T, w *writer, q string) string {
		t.Helper()
		var s string
		if err := w.db.QueryRow(q).Scan(&s); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return s
	}
	check := func(t *testing.T, w *writer, want ...migration) {
		t.Helper()
		for _, m := range want {
			if got := text(t, w, "SELECT name FROM schema_migrations WHERE version = "+strconv.Itoa(m.version)); got != m.name {
				t.Fatalf("version %d holds %q, want %q", m.version, got, m.name)
			}
		}
		text(t, w, "SELECT name FROM pragma_table_info('media_servers') WHERE name = 'extra_path_mappings'")
		text(t, w, "SELECT name FROM sqlite_schema WHERE type = 'index' AND name = 'downloads_downloader_active'")
		text(t, w, "SELECT name FROM pragma_table_info('downloads') WHERE name = 'partial_tracks'")
	}
	var since []migration
	for _, m := range built {
		if m.version > 240 {
			since = append(since, m)
		}
	}
	seed := func(t *testing.T, w *writer) {
		t.Helper()
		if _, err := w.db.Exec(`INSERT INTO downloaders(id, created_at, created_by, updated_at, updated_by, name, adapter, protocol, url)
			VALUES (1, '', '', '', '', 'Sab', 'sabnzbd', 'usenet', 'http://x');
			INSERT INTO downloads(id, created_at, created_by, updated_at, updated_by, downloader_id, external_id, started_by, partial_tracks)
			VALUES (1, '', '', '', '', 1, 'a', '', 1)`); err != nil {
			t.Fatal(err)
		}
	}
	const kept = "SELECT partial_tracks FROM downloads WHERE id = 1"

	// steps 1 is an update cut off after upstream's step took the old row.
	for name, steps := range map[string]int{"whole": len(built), "cut off": 1} {
		t.Run(name, func(t *testing.T) {
			w, run := start(t, fork)
			seed(t, w)
			run(real, steps)
			run(real, len(built))
			check(t, w, since...)
			if text(t, w, kept) != "1" {
				t.Fatal("the stored value was lost")
			}
		})
	}
	t.Run("never ran the fork's step", func(t *testing.T) {
		w, run := start(t, upTo(242))
		run(real, len(built))
		check(t, w, since...)
	})
	t.Run("the fork's file is renumbered again", func(t *testing.T) {
		w, run := start(t, real)
		seed(t, w)
		next := upTo(own.version - 1)
		next["0"+strconv.Itoa(own.version)+"_later.sql"] = file("CREATE TABLE later(x);")
		moved := migration{version: own.version + 7, name: "0" + strconv.Itoa(own.version+7) + "_partial_tracks.sql"}
		next[moved.name] = file(own.sql)
		run(next, len(built))
		check(t, w, migration{version: own.version, name: "0" + strconv.Itoa(own.version) + "_later.sql"}, moved)
		text(t, w, "SELECT name FROM sqlite_schema WHERE name = 'later'")
		if text(t, w, kept) != "1" {
			t.Fatal("the stored value was lost")
		}
	})
}
