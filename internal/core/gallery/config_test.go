package gallery

import "testing"

func TestValidateGalleryName(t *testing.T) {
	t.Parallel()
	valid := []string{"default", "a", "stock_1", "StockSet-2"}
	invalid := []string{"", "with space", "weird/slash", "dot.name", "accénté"}
	for _, n := range valid {
		t.Run("valid/"+n, func(t *testing.T) {
			t.Parallel()
			if err := ValidateGalleryName(n); err != nil {
				t.Errorf("ValidateGalleryName(%q) = %v, want nil", n, err)
			}
		})
	}
	for _, n := range invalid {
		t.Run("invalid/"+n, func(t *testing.T) {
			t.Parallel()
			if err := ValidateGalleryName(n); err == nil {
				t.Errorf("ValidateGalleryName(%q) = nil, want error", n)
			}
		})
	}
}

func TestNormalizeIgnoreNamesTheEntryItRefuses(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"[abc", `"[abc" is not a valid pattern`},
		{"*", `"*" would leave out every file`},
		{"/**/", `"/**" would leave out every file`},
	} {
		if _, err := NormalizeIgnore([]string{"ok", c.in}); err == nil || err.Error() != c.want {
			t.Errorf("NormalizeIgnore(%q) = %v, want %q", c.in, err, c.want)
		}
	}
}

func TestANewGalleryCannotTakeThePluginsDataFolder(t *testing.T) {
	for name, ok := range map[string]bool{"plugin-data": false, "Plugin-Data": false, "plugins": true, "a b": false} {
		if err := ValidateNewGalleryName(name); (err == nil) != ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
