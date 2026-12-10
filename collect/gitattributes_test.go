package collect

import "testing"

func TestAttributesExcluded(t *testing.T) {
	tests := []struct {
		name  string
		rules string
		file  string
		want  bool
	}{
		{"no rules", "", "a.lur", false},
		{"comment and blank lines", "# a.lur linguist-vendored\n\n", "a.lur", false},
		{"basename pattern at root", "*.lur linguist-vendored", "a.lur", true},
		{"basename pattern at depth", "*.lur linguist-vendored", "x/y/a.lur", true},
		{"basename pattern is case sensitive", "*.lur linguist-vendored", "a.LUR", false},
		{"exact basename at depth", "gen.lur linguist-generated", "src/gen.lur", true},
		{"question mark", "a?.lur linguist-vendored", "ab.lur", true},
		{"question mark needs a character", "a?.lur linguist-vendored", "a.lur", false},
		{"star stays in a segment", "src/*.lur linguist-vendored", "src/deep/a.lur", false},
		{"star in a segment", "src/*.lur linguist-vendored", "src/a.lur", true},
		{"slash anchors to the root", "src/*.lur linguist-vendored", "x/src/a.lur", false},
		{"leading slash anchors to the root", "/a.lur linguist-vendored", "a.lur", true},
		{"leading slash does not match deeper", "/a.lur linguist-vendored", "x/a.lur", false},
		{"trailing double star matches below", "vendor/** linguist-vendored", "vendor/a/b.lur", true},
		{"trailing double star needs something below", "vendor/** linguist-vendored", "vendor", false},
		{"trailing double star is anchored", "vendor/** linguist-vendored", "x/vendor/a.lur", false},
		{"leading double star matches zero directories", "**/vendor/*.lur linguist-vendored", "vendor/a.lur", true},
		{"leading double star matches many directories", "**/vendor/*.lur linguist-vendored", "a/b/vendor/c.lur", true},
		{"middle double star", "a/**/z.lur linguist-vendored", "a/z.lur", true},
		{"middle double star deep", "a/**/z.lur linguist-vendored", "a/b/c/z.lur", true},
		{"middle double star other leaf", "a/**/z.lur linguist-vendored", "a/b/y.lur", false},
		{"documentation", "docs/** linguist-documentation", "docs/a.lur", true},
		{"generated", "*.lur linguist-generated", "a.lur", true},
		{"equals true", "*.lur linguist-vendored=true", "a.lur", true},
		{"equals false", "*.lur linguist-vendored=false", "a.lur", false},
		{"unrelated attribute", "*.lur text eol=lf", "a.lur", false},
		{"unset attribute", "*.lur -linguist-vendored", "a.lur", false},
		{"last line wins when unset", "*.lur linguist-vendored\nsrc/*.lur -linguist-vendored", "src/a.lur", false},
		{"last line wins when reset", "*.lur linguist-vendored\nsrc/*.lur -linguist-vendored\n*.lur linguist-vendored", "src/a.lur", true},
		{"bang resets", "*.lur linguist-vendored\n*.lur !linguist-vendored", "a.lur", false},
		{"earlier line still applies elsewhere", "*.lur linguist-vendored\nsrc/*.lur -linguist-vendored", "other/a.lur", true},
		{"attributes are tracked separately", "*.lur linguist-vendored\n*.lur -linguist-documentation", "a.lur", true},
		{"several attributes on a line", "*.lur text linguist-generated", "a.lur", true},
		{"crlf line endings", "*.lur linguist-vendored\r\n", "a.lur", true},
		{"trailing slash pattern is ignored", "vendor/ linguist-vendored", "vendor/a.lur", false},
		{"invalid glob never matches", "[a.lur linguist-vendored", "a.lur", false},
		{"macro line is ignored", "[attr]x linguist-vendored", "a.lur", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseAttributes([]byte(tt.rules)).excluded(tt.file); got != tt.want {
				t.Fatalf("excluded(%q) with %q = %v, want %v", tt.file, tt.rules, got, tt.want)
			}
		})
	}
}
