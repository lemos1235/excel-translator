package inlinetag

import (
	"errors"
	"reflect"
	"testing"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name string
		s    string
		n    int
		want []Piece
	}{
		{"no tags", "plain", 0, []Piece{{0, "plain"}}},
		{"one pair", "a [[OPEN_001]]b[[CLOSE_001]] c", 1, []Piece{{0, "a "}, {1, "b"}, {0, " c"}}},
		{"reordered", "[[OPEN_002]]x[[CLOSE_002]][[OPEN_001]]y[[CLOSE_001]]", 2, []Piece{{2, "x"}, {1, "y"}}},
		{"lenient spacing and full-width", "［［ OPEN_1 ］］b[[CLOSE_01 ]]", 1, []Piece{{1, "b"}}},
		{"empty tagged text", "a[[OPEN_001]][[CLOSE_001]]", 1, []Piece{{0, "a"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse(tt.s, tt.n)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseMismatch(t *testing.T) {
	tests := []struct {
		name string
		s    string
		n    int
	}{
		{"missing pair", "a b", 1},
		{"opened twice", "[[OPEN_001]]a[[CLOSE_001]][[OPEN_001]]b[[CLOSE_001]]", 1},
		{"nested", "[[OPEN_001]][[OPEN_002]]a[[CLOSE_002]][[CLOSE_001]]", 2},
		{"interleaved", "[[OPEN_001]]a[[OPEN_002]]b[[CLOSE_001]]c[[CLOSE_002]]", 2},
		{"close before open", "[[CLOSE_001]]a[[OPEN_001]]", 1},
		{"never closed", "[[OPEN_001]]a", 1},
		{"unknown id", "[[OPEN_002]]a[[CLOSE_002]]", 1},
		{"zero id", "[[OPEN_000]]a[[CLOSE_000]]", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Parse(tt.s, tt.n); !errors.Is(err, ErrMismatch) {
				t.Errorf("err = %v, want ErrMismatch", err)
			}
		})
	}
}

func TestValidateStripCount(t *testing.T) {
	src := "The " + Open(1) + "directors" + Close(1) + " met " + Open(2) + "today" + Close(2)
	if got := Count(src); got != 2 {
		t.Errorf("Count = %d, want 2", got)
	}
	if got := Strip(src); got != "The directors met today" {
		t.Errorf("Strip = %q", got)
	}
	if !HasTags(src) || HasTags("plain") {
		t.Error("HasTags misreports")
	}
	if err := Validate("plain", "anything [[OPEN_001]]"); err != nil {
		t.Errorf("Validate without source tags: %v", err)
	}
	if err := Validate(src, "董事"+Open(1)+"今天"+Close(1)); err == nil {
		t.Error("Validate accepted a translation missing tag 2")
	}
	if err := Validate(src, Open(2)+"今天"+Close(2)+Open(1)+"董事"+Close(1)+"开会"); err != nil {
		t.Errorf("Validate rejected reordered tags: %v", err)
	}
}

func TestStripLoose(t *testing.T) {
	tests := map[string]string{
		"[OPEN_001]董事[CLOSE_001]均出席":          "董事均出席",
		"【OPEN_001】董事【CLOSE_001】":             "董事",
		"[[OPEN_001]董事[CLOSE_001]]":           "董事",
		"［［ OPEN_1 ］］董事［［CLOSE_1］］":           "董事",
		"董事 OPEN_001 均出席":                     "董事  均出席",
		"REOPEN_1 and OPEN_SOURCE stay as is": "REOPEN_1 and OPEN_SOURCE stay as is",
	}
	for in, want := range tests {
		if got := Strip(in); got != want {
			t.Errorf("Strip(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidIgnoresLiteralTagText(t *testing.T) {
	for _, s := range []string{"plain", "a [[OPEN_001]] alone", "[[OPEN_005]]x[[CLOSE_005]]"} {
		if Valid(s) {
			t.Errorf("Valid(%q) = true", s)
		}
		if err := Validate(s, "译文"); err != nil {
			t.Errorf("Validate(%q) = %v, want nil", s, err)
		}
	}
	if !Valid("a " + Open(1) + "b" + Close(1)) {
		t.Error("Valid rejected a well-formed tagged text")
	}
}
