package shadow

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// putModel installs name the way the controller's sync does: written beside,
// then renamed over whatever was there.
func putModel(t *testing.T, name, body string, mtime time.Time) {
	t.Helper()
	p := filepath.Join(Dir(), name+".onnx")
	if err := os.WriteFile(p+".tmp", []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p+".tmp", mtime, mtime); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p+".tmp", p); err != nil {
		t.Fatal(err)
	}
}

// A classifier replaced under its own name must rebuild the scorer (#1444):
// the names alone all still match. Same size, because a re-trained openWakeWord
// head usually is.
func TestAReplacedClassifierIsStale(t *testing.T) {
	t.Setenv("EM_OWW_DIR", t.TempDir())
	t0 := time.Unix(1_800_000_000, 0)
	const one, two = "/data/oww_models/word_one.onnx", "word_two_v0.1"
	putModel(t, "word_one", "old1", t0)
	putModel(t, "word_two_v0.1", "old2", t0)
	built := CurrentFiles(one, two)
	if built.Classifier == "" || built.Classifier2 == "" {
		t.Fatalf("no signature for an installed classifier: %+v", built)
	}

	if built.Stale(CurrentFiles(one, two)) {
		t.Error("nothing changed: every reconnect pushes the config, and this would rebuild on each")
	}
	putModel(t, "word_one", "new1", t0.Add(time.Second))
	if !built.Stale(CurrentFiles(one, two)) {
		t.Error("the first word's file was replaced and the old weights would go on scoring")
	}
	putModel(t, "word_one", "old1", t0)
	putModel(t, "word_two_v0.1", "new2", t0.Add(time.Second))
	if !built.Stale(CurrentFiles(one, two)) {
		t.Error("the second word's file was replaced and the old weights would go on scoring")
	}
}

func TestWhatElseIsStale(t *testing.T) {
	t.Setenv("EM_OWW_DIR", t.TempDir())
	t0 := time.Unix(1_800_000_000, 0)
	putModel(t, "one", "1", t0)
	built := CurrentFiles("one", "two") // the second word is not installed yet
	if built.Stale(CurrentFiles("one", "two")) {
		t.Error("a second word still missing must not rebuild on every push")
	}
	if !built.Stale(CurrentFiles("other", "two")) || !built.Stale(CurrentFiles("one", "")) {
		t.Error("a changed wake word must rebuild")
	}
	putModel(t, "two", "2", t0)
	if !built.Stale(CurrentFiles("one", "two")) {
		t.Error("the second word arrived and is not picked up")
	}
	built = CurrentFiles("one", "two")
	putModel(t, "embedding_stream", "s", t0)
	if !built.Stale(CurrentFiles("one", "two")) {
		t.Error("the streaming embedding arrived and is not picked up")
	}

	// Gone missing: the running scorer still works, and rebuilding would
	// trade it for an error.
	built = CurrentFiles("one", "two")
	if err := os.Remove(filepath.Join(Dir(), "one.onnx")); err != nil {
		t.Fatal(err)
	}
	if built.Stale(CurrentFiles("one", "two")) {
		t.Error("a missing classifier would take down a working scorer")
	}

	// One word given twice has no second file, so it never "arrives".
	putModel(t, "one", "1", t0)
	if b := CurrentFiles("one", "/data/oww_models/one.onnx"); b.Classifier2 != "" {
		t.Errorf("the same word twice has a second file: %q", b.Classifier2)
	}
}
