package ort

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A session is shared by file, not by name (#1444). Needs no runtime.
func TestAReplacedFileHasItsOwnShareKey(t *testing.T) {
	p := filepath.Join(t.TempDir(), "word.onnx")
	t0 := time.Unix(1_800_000_000, 0)
	put := func(body string, at time.Time) {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	put("old", t0)
	old := shareKey(p, DefaultOptions())
	if shareKey(p, DefaultOptions()) != old {
		t.Error("an unchanged file must keep its key, or no two scorers share a session")
	}
	put("new", t0.Add(time.Second))
	if shareKey(p, DefaultOptions()) == old {
		t.Error("a replaced file keeps the old key: its old session would be handed back")
	}
}

// The rebuild as the firmware does it, on real sessions: the new scorer opens
// on the replaced file while the old one is still open, and closing the old
// one must free only its own. Needs the runtime (see models in ort_test.go)
// and EM_OWW_CLASSIFIER_B, a second classifier with other weights.
func TestAReplacedModelIsLoadedWhileTheOldOneIsOpen(t *testing.T) {
	lib, dir := os.Getenv("EM_ORT_LIB"), os.Getenv("EM_OWW_MODELS")
	a, b := os.Getenv("EM_OWW_CLASSIFIER"), os.Getenv("EM_OWW_CLASSIFIER_B")
	if lib == "" || dir == "" || a == "" || b == "" {
		t.Skip("set EM_ORT_LIB, EM_OWW_MODELS, EM_OWW_CLASSIFIER and EM_OWW_CLASSIFIER_B")
	}
	rt, err := Open(lib)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "word.onnx")
	at := time.Unix(1_800_000_000, 0)
	install := func(src string) {
		body, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p+".tmp", body, 0o644); err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Second)
		if err := os.Chtimes(p+".tmp", at, at); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(p+".tmp", p); err != nil {
			t.Fatal(err)
		}
	}
	open := func() *Inferer {
		inf, err := rt.NewInferer(Models{
			Melspec:    filepath.Join(dir, "melspectrogram.onnx"),
			Embedding:  filepath.Join(dir, "embedding_model.onnx"),
			Classifier: p,
		}, DefaultOptions())
		if err != nil {
			t.Fatal(err)
		}
		return inf
	}
	base := len(rt.shared)

	install(a)
	old, tap := open(), open()
	if old.cls != tap.cls || old.cls.refs != 2 {
		t.Fatalf("two scorers on one file do not share it (refs %d)", old.cls.refs)
	}
	install(b)
	next := open()
	if next.cls == old.cls {
		t.Fatal("the replaced file came back as the old session")
	}
	if next.mel != old.mel || next.emb != old.emb {
		t.Error("the unchanged feature models were loaded again")
	}
	if old.cls.refs != 2 || next.cls.refs != 1 {
		t.Errorf("refs %d and %d, want 2 and 1", old.cls.refs, next.cls.refs)
	}

	features := make([]float32, 16*96)
	for i := range features {
		features[i] = float32(i%13) - 6
	}
	score := func(i *Inferer) float32 {
		v, err := i.Classify(features)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	was, is := score(old), score(next)
	if was == is {
		t.Skipf("both classifiers score %v here: they tell the test nothing", was)
	}

	old.Close()
	if got := score(tap); got != was {
		t.Errorf("the old session gives %v with one of its two scorers closed, want %v", got, was)
	}
	tap.Close()
	if got := score(next); got != is {
		t.Errorf("the new session gives %v after the old one was freed, want %v", got, is)
	}
	again := open()
	if again.cls != next.cls || next.cls.refs != 2 {
		t.Error("a later scorer does not share the new session")
	}
	again.Close()
	next.Close()
	if len(rt.shared) != base {
		t.Errorf("%d sessions left open", len(rt.shared)-base)
	}
}
