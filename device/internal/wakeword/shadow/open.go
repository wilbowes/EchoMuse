package shadow

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wilbowes/EchoMuse/internal/wakeword"
	"github.com/wilbowes/EchoMuse/internal/wakeword/melnative"
	"github.com/wilbowes/EchoMuse/internal/wakeword/ort"
)

// DefaultDir is where the ONNX Runtime library and the models live on the
// device. Overridable with EM_OWW_DIR, mainly so the same binary can be
// pointed at a scratch directory while iterating.
//
// The library is NOT part of the firmware: it is 12.3MB, it changes far less
// often than the binary, and embedding it would double both the OTA payload and
// the space taken by the A/B slots. It is installed out of band, and its
// absence is an ordinary, expected condition — see Open.
const DefaultDir = "/data/local/share/echomuse/oww"

// Dir returns the configured model directory.
func Dir() string {
	if d := os.Getenv("EM_OWW_DIR"); d != "" {
		return d
	}
	return DefaultDir
}

// ModelStem turns the controller's owwModel value into the classifier filename
// stem, mirroring em_oww_models.prediction_key EXACTLY.
//
// That value is a bare name for built-in models ("hey_mycroft_v0.1") and a file
// PATH for custom ones. Python's rule is: strip to the filename stem only when
// the value ends in ".onnx", otherwise pass it through untouched.
//
// The untouched case is the whole point, and getting it wrong is not
// hypothetical — an earlier version used filepath.Ext, which sees ".1" as the
// extension of "hey_mycroft_v0.1" and went looking for hey_mycroft_v0.onnx. A
// version suffix is not a file extension.
func ModelStem(owwModel string) string {
	name := strings.TrimSpace(owwModel)
	if !strings.HasSuffix(name, ".onnx") {
		return name
	}
	return strings.TrimSuffix(filepath.Base(name), ".onnx")
}

// Open loads ONNX Runtime and the three models for owwModel, and starts a
// Scorer.
//
// A missing library or model returns an error and is NOT a failure of the
// device: shadow mode is off until someone installs them, the caller logs it
// once and carries on with controller-side wake word. That is the whole reason
// the runtime is dlopen'd rather than linked.
func Open(owwModel, owwModel2 string, threshold float32,
	onCross func(word int, score, threshold float32, at time.Time)) (*Scorer, error) {
	dir := Dir()
	stem := ModelStem(owwModel)
	if stem == "" {
		return nil, fmt.Errorf("shadow: no wake word model configured")
	}

	models := ort.Models{
		Melspec:    filepath.Join(dir, "melspectrogram.onnx"),
		Embedding:  filepath.Join(dir, "embedding_model.onnx"),
		Classifier: filepath.Join(dir, stem+".onnx"),
	}
	// A second wake word (#112) shares the melspectrogram and embedding; its
	// classifier is one more small head. Same stem rules as the first; the
	// same word twice is one word.
	if stem2 := ModelStem(owwModel2); stem2 != "" && stem2 != stem {
		models.Classifier2 = filepath.Join(dir, stem2+".onnx")
	}
	// Checked up front so the log names the missing file. ORT's own error for a
	// bad path mentions neither which of the three it was nor what was expected
	// there, and this is a path people will get wrong while installing by hand.
	for what, p := range map[string]string{
		"melspectrogram model": models.Melspec,
		"embedding model":      models.Embedding,
		"classifier model":     models.Classifier,
	} {
		if _, err := os.Stat(p); err != nil {
			return nil, fmt.Errorf("shadow: %s not installed at %s", what, p)
		}
	}

	// A missing second word never costs the first: the Echo scores the one it
	// has and the info line says why (the controller installs before it
	// switches, so this is the hand-installed or half-synced case).
	second := ""
	if models.Classifier2 != "" && !fileExists(models.Classifier2) {
		second = " (second word not installed at " + models.Classifier2 + ")"
		models.Classifier2 = ""
	}

	// The streaming embedding is optional (#893): without the file, or with
	// one that fails its self-check, the stock model scores as before.
	if p := filepath.Join(dir, EmbeddingStreamFile); fileExists(p) {
		models.EmbeddingStream = p
	}

	lib := filepath.Join(dir, "libonnxruntime.so")
	rt, err := ort.Open(lib)
	if err != nil {
		return nil, fmt.Errorf("shadow: %w", err)
	}
	inf, err := rt.NewInferer(models, ort.DefaultOptions())
	if err != nil {
		return nil, fmt.Errorf("shadow: %w", err)
	}

	// The melspectrogram natively on pffft when it agrees with this model
	// (melnative.Checked): it was half the wake word's CPU through ORT, 4.8ms
	// per 80ms chunk on C95 against 0.17ms (2026-11-17). Otherwise ORT's.
	var scoring wakeword.Inferer = inf
	var closer io.Closer = inf
	mel := "native"
	if h, why := melnative.Checked(inf); h != nil {
		scoring, closer = h, h
	} else {
		mel = "onnxruntime (" + why + ")"
	}

	s := NewScorer(scoring, threshold, onCross)
	s.closer = closer
	words := stem
	if models.Classifier2 != "" {
		words += " + " + strings.TrimSuffix(filepath.Base(models.Classifier2), ".onnx")
	}
	s.info = fmt.Sprintf("onnxruntime %s, model %s%s, xnnpack=%v, streaming embedding: %s, melspectrogram: %s",
		rt.Version(), words, second, inf.XNNPACKActive(), inf.StreamStatus(), mel)
	return s, nil
}

// EmbeddingStreamFile is the streaming embedding model's name in Dir(). It
// must match em_oww_assets.STREAM_EMBEDDING on the controller, which installs
// it.
const EmbeddingStreamFile = "embedding_stream.onnx"

// Built identifies what a scorer was built from: the wake words, and the
// files they were read from as size and modification time ("" when absent).
// Take it with CurrentFiles BEFORE Open, so a file replaced while Open runs
// still reads as changed at the next config push.
type Built struct {
	Model, Model2           string
	Classifier, Classifier2 string
	// Stream is the streaming embedding (#893): the controller installs it
	// after connect. One that fails its self-check keeps its signature, so it
	// is tried once and not on every push.
	Stream string
}

// CurrentFiles is Built for these wake words with the files as they are now.
// The same word twice is one word, as in Open, so it has no second file.
func CurrentFiles(model, model2 string) Built {
	b := Built{Model: model, Model2: model2,
		Stream: ort.FileSig(filepath.Join(Dir(), EmbeddingStreamFile))}
	sig := func(stem string) string {
		if stem == "" {
			return ""
		}
		return ort.FileSig(filepath.Join(Dir(), stem+".onnx"))
	}
	stem, stem2 := ModelStem(model), ModelStem(model2)
	b.Classifier = sig(stem)
	if stem2 != stem {
		b.Classifier2 = sig(stem2)
	}
	return b
}

// Stale reports whether a running scorer built from b must be rebuilt to
// score what now describes. A classifier replaced under its own name counts:
// a re-trained model reuses its name, and so does one re-sent with wake-end
// templates stamped in (#1444). A classifier that has gone missing does not:
// the running scorer still works and a rebuild would only fail, and the file
// that replaces it will differ from b.
func (b Built) Stale(now Built) bool {
	replaced := func(old, cur string) bool { return cur != "" && cur != old }
	return b.Model != now.Model || b.Model2 != now.Model2 || b.Stream != now.Stream ||
		replaced(b.Classifier, now.Classifier) || replaced(b.Classifier2, now.Classifier2)
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
