package main

import (
	"errors"
	"io/fs"
	"log"
	"path/filepath"

	"github.com/wilbowes/EchoMuse/internal/wakeend"
	"github.com/wilbowes/EchoMuse/internal/wakeword/shadow"
)

// openWakeEnd reads the templates stamped into the wake word's classifier.
// Absence is ordinary (a model trained before templates, or not stamped) and
// keeps the fixed lead; it is logged at each model load, once per change.
func openWakeEnd(model string) *wakeend.Finder {
	p := filepath.Join(shadow.Dir(), shadow.ModelStem(model)+".onnx")
	ts, err := wakeend.LoadModel(p)
	if err != nil {
		if errors.Is(err, wakeend.ErrNone) || errors.Is(err, fs.ErrNotExist) {
			log.Printf("[wakeend] no templates in %s: sessions keep the fixed lead", p)
		} else {
			log.Printf("[wakeend] %s: %v: sessions keep the fixed lead", p, err)
		}
		return nil
	}
	f, err := wakeend.NewFinder(ts)
	if err != nil {
		log.Printf("[wakeend] %v: sessions keep the fixed lead", err)
		return nil
	}
	log.Printf("[wakeend] %d templates from %s", ts.Len(), p)
	return f
}
