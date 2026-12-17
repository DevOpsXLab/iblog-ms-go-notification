package notification

import (
	"strings"
	"testing"
)

func TestWorth(t *testing.T) {
	cases := []struct {
		a    Activity
		want bool
	}{
		{Activity{Recipient: 1, Actor: 2, Kind: Like}, true},
		{Activity{Recipient: 1, Actor: 1, Kind: Like}, false},
		{Activity{Recipient: 0, Actor: 2, Kind: Like}, false},
		{Activity{Recipient: 1, Actor: 2, Kind: "nope"}, false},
	}
	for _, c := range cases {
		if got := c.a.Worth(); got != c.want {
			t.Errorf("%+v: got %v", c.a, got)
		}
	}
}

func TestGroupKey(t *testing.T) {
	like1 := Activity{Recipient: 1, Actor: 2, Kind: Like, PostID: 9}
	like2 := Activity{Recipient: 1, Actor: 3, Kind: Like, PostID: 9}
	if like1.GroupKey() != like2.GroupKey() {
		t.Fatal("likes on one post must fold")
	}
	c1 := Activity{Recipient: 1, Actor: 2, Kind: Comment, PostID: 9, CommentID: 5}
	c2 := Activity{Recipient: 1, Actor: 2, Kind: Comment, PostID: 9, CommentID: 6}
	if c1.GroupKey() == c2.GroupKey() {
		t.Fatal("comments must not fold")
	}
}

func TestTrimmedAndPrefs(t *testing.T) {
	a := Activity{Excerpt: strings.Repeat("ж", 300)}
	if n := len([]rune(a.Trimmed())); n != maxExcerpt {
		t.Fatalf("trimmed to %d runes", n)
	}
	p := Preferences{Like: {Kind: Like, InApp: false}}
	if p.For(Like).InApp || !p.For(Follow).InApp || !p.For(NewPost).Email || p.For(Clap).Email {
		t.Fatalf("prefs = %+v", p.List())
	}
	if Validate([]Preference{{Kind: "x"}}) == nil {
		t.Fatal("unknown kind accepted")
	}
}
