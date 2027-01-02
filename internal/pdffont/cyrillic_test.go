package pdffont

import "testing"

func TestCyrillicGlyphNames(t *testing.T) {
	for name, want := range map[string]rune{
		"afii10017": 'А', "afii10049": 'Я', "afii10065": 'а', "afii10097": 'я',
		"afii10050": 'Ґ', "afii10098": 'ґ', "afii10053": 'Є', "afii10101": 'є',
		"afii10055": 'І', "afii10103": 'і', "afii10056": 'Ї', "afii10104": 'ї',
		"afii10062": 'Ў', "afii10110": 'ў', "afii10145": 'Џ', "afii61352": '№',
		"Decyrillic": 'Д', "yicyrillic": 'ї', "gheupturncyrillic": 'ґ', "uni0491": 'ґ',
		"afii10021.sc": 'Д',
	} {
		if r, ok := RuneOfGlyphName(name); !ok || r != want {
			t.Errorf("%s: %q, %v, want %q", name, r, ok, want)
		}
	}
	// The table must not contradict the ones read before it.
	for name, r := range cyrillicRunes {
		if got, ok := RuneOfGlyphName(name); !ok || got != r {
			t.Errorf("%s: %q, want %q", name, got, r)
		}
	}
}
