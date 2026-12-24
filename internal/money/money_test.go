package money

import "testing"

func TestParse(t *testing.T) {
	for in, want := range map[string]Micros{
		"0":                    0,
		"7":                    7_000_000,
		"98.7654":              98_765_400,
		"129.46956147":         129_469_561,
		"0.0000005":            1,
		"0.00000049":           0,
		"-0.0000005":           -1,
		"-3.5":                 -3_500_000,
		"1.5e-5":               15,
		"2E+2":                 200_000_000,
		"9223372036854.775807": 9_223_372_036_854_775_807,
	} {
		if got, err := Parse(in); err != nil || got != want {
			t.Errorf("Parse(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
}

func TestParseRejects(t *testing.T) {
	for _, in := range []string{
		"", " 1", "1 ", "abc", "1,5", ".5", "5.", "+1", "--1", "1/2", "0x10", "1_000",
		"NaN", "Inf", "1e999999999", "1e99", "9223372036854.775808", "null",
	} {
		if got, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) = %d, want an error", in, got)
		}
	}
}
