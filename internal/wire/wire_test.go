package wire

import (
	"strings"
	"testing"
)

func TestNames(t *testing.T) {
	for _, s := range []string{"a", "my-agent", "x_1"} {
		if !GoodName(s) {
			t.Error(s)
		}
	}
	for _, s := range []string{"", "-a", "../a", "a b", "A/", "a\n", strings.Repeat("a", 200)} {
		if GoodName(s) {
			t.Errorf("%q", s)
		}
	}
	for _, s := range []string{"main", "release/2.0", BranchRoot + "1-x"} {
		if !GoodBranch(s) {
			t.Error(s)
		}
	}
	for _, s := range []string{"", "-x", "--exec=x", "a..b", "a b", "/a", "a/", "a.lock", "x@{1}", "a\\b", "a~1", "a:b", "a//b", ".a"} {
		if GoodBranch(s) {
			t.Errorf("%q", s)
		}
	}
	if GoodSum("abc") || GoodSum(strings.Repeat("g", 40)) || !GoodSum(strings.Repeat("a", 40)) {
		t.Error("names of commits")
	}
}

func TestSlugIsAlwaysAGoodBranch(t *testing.T) {
	for _, s := range []string{"", "  ", "Tidy --all", "--help", "ȺȺȺ İstanbul", "漢字 שלום", "a.lock", "a..b", strings.Repeat("long word ", 50), "\x00\x1b[31m"} {
		if b := BranchRoot + "1-" + Slug(s) + "-abc123"; !GoodBranch(b) || len(b) > 120 {
			t.Errorf("%q gives %q", s, b)
		}
	}
}

func TestClean(t *testing.T) {
	if s := Clean("a\x1b[31m\x00b\u202ec\r\nd", 100, false); strings.ContainsAny(s, "\x1b\x00\n\u202e") {
		t.Errorf("%q", s)
	}
	if s := Clean("a\r\nb\tc", 100, true); s != "a\nb\tc" {
		t.Errorf("%q", s)
	}
	if s := Clean(strings.Repeat("ä", 50), 11, false); s != strings.Repeat("ä", 11) {
		t.Errorf("%q", s)
	}
}
