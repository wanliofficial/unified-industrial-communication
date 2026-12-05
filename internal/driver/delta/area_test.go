package delta

import (
	"testing"

	"uic/internal/model"
)

func TestLookupWordAreas(t *testing.T) {
	cases := map[string]model.MappingArea{
		"d":  model.MappingHolding,
		"r":  model.MappingHolding,
		"td": model.MappingHolding,
		"tc": model.MappingHolding,
		"tn": model.MappingHolding,
		"cn": model.MappingHolding,
	}
	for area, want := range cases {
		got, ok := Lookup(area)
		if !ok {
			t.Fatalf("Lookup(%q) ok=false, want true", area)
		}
		if got != want {
			t.Fatalf("Lookup(%q) = %v, want %v", area, got, want)
		}
	}
}

func TestLookupBitAreas(t *testing.T) {
	cases := map[string]model.MappingArea{
		"m": model.MappingCoil,
		"s": model.MappingCoil,
		"y": model.MappingCoil,
		"t": model.MappingCoil,
		"c": model.MappingCoil,
		"x": model.MappingDiscrete,
	}
	for area, want := range cases {
		got, ok := Lookup(area)
		if !ok {
			t.Fatalf("Lookup(%q) ok=false", area)
		}
		if got != want {
			t.Fatalf("Lookup(%q) = %v, want %v", area, got, want)
		}
	}
}

func TestLookupNormalizesCaseAndSpace(t *testing.T) {
	if _, ok := Lookup("  D "); !ok {
		t.Fatal(`Lookup("  D ") ok=false`)
	}
	if _, ok := Lookup("X"); !ok {
		t.Fatal(`Lookup("X") ok=false`)
	}
}

func TestLookupRejectsUnknown(t *testing.T) {
	for _, a := range []string{"", "zzz", "dt"} {
		if _, ok := Lookup(a); ok {
			t.Fatalf("Lookup(%q) ok=true, want false", a)
		}
	}
}

func TestKeys(t *testing.T) {
	keys := Keys()
	if len(keys) != 12 {
		t.Fatalf("len(Keys()) = %d, want 12: %v", len(keys), keys)
	}
	for i := 1; i < len(keys); i++ {
		if keys[i-1] >= keys[i] {
			t.Fatalf("Keys() 未排序: %v", keys)
		}
	}
}

func TestOctalLabel(t *testing.T) {
	if got := OctalLabel("x", 8); got != "X10" {
		t.Fatalf(`OctalLabel("x", 8) = %q, want "X10"`, got)
	}
	if got := OctalLabel("y", 7); got != "Y7" {
		t.Fatalf(`OctalLabel("y", 7) = %q, want "Y7"`, got)
	}
	if got := OctalLabel("d", 8); got != "" {
		t.Fatalf(`OctalLabel("d", 8) = %q, want ""`, got)
	}
}
