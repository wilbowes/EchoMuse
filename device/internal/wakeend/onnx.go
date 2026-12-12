package wakeend

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
)

// MetadataKey names the templates inside a wake word classifier: an ONNX
// ModelProto metadata_props entry (field 14, key/value strings) whose value is
// a .wakeend file in base64. ONNX Runtime, openWakeWord and onnx.checker load
// the model unchanged with it present (checked 2026-12-10 on
// hey_jarvis_v0.1.onnx), so one file carries the word and its templates.
const MetadataKey = "echomuse.wakeend.v1"

const fieldMetadataProps = 14

// FromONNX returns the templates stamped into a classifier, or ErrNone. Only
// the top level of the ModelProto is walked; the graph is skipped by length.
// The last entry with the key wins, as a protobuf merge of an appended entry
// would have it.
func FromONNX(b []byte) (*Templates, error) {
	var val []byte
	err := walk(b, func(field int, payload []byte) error {
		if field != fieldMetadataProps {
			return nil
		}
		var k, v []byte
		if err := walk(payload, func(f int, p []byte) error {
			switch f {
			case 1:
				k = p
			case 2:
				v = p
			}
			return nil
		}); err != nil {
			return err
		}
		if string(k) == MetadataKey {
			val = v
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if val == nil {
		return nil, ErrNone
	}
	raw, err := base64.StdEncoding.DecodeString(string(val))
	if err != nil {
		return nil, errors.New("wakeend: templates not base64")
	}
	return Parse(raw)
}

// ErrNone: the classifier carries no templates.
var ErrNone = errors.New("wakeend: no templates in the model")

// LoadModel reads the templates stamped into a classifier file.
func LoadModel(path string) (*Templates, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return FromONNX(b)
}

// walk calls fn for every length-delimited field of one protobuf message and
// skips the rest. Groups (wire types 3, 4) are not used by ONNX and are an
// error, as is anything running past the end.
func walk(b []byte, fn func(field int, payload []byte) error) error {
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			return errTrunc
		}
		b = b[n:]
		field, wire := int(key>>3), key&7
		switch wire {
		case 0:
			_, n := binary.Uvarint(b)
			if n <= 0 {
				return errTrunc
			}
			b = b[n:]
		case 1, 5:
			w := 8
			if wire == 5 {
				w = 4
			}
			if len(b) < w {
				return errTrunc
			}
			b = b[w:]
		case 2:
			l, n := binary.Uvarint(b)
			if n <= 0 || l > uint64(len(b)-n) {
				return errTrunc
			}
			if err := fn(field, b[n:n+int(l)]); err != nil {
				return err
			}
			b = b[n+int(l):]
		default:
			return errors.New("wakeend: unsupported protobuf wire type")
		}
	}
	return nil
}

var errTrunc = errors.New("wakeend: model truncated")
