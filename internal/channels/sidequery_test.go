package channels

import "testing"

func TestParseSideCommand(t *testing.T) {
	cases := []struct {
		text, kind, target, question string
		recognized, bad              bool
	}{
		{"/btw @打杂的 当前进度如何？", "progress", "打杂的", "", true, false},
		{"/BTW\t@dev\nwhy\nagain", "btw", "dev", "why\nagain", true, false},
		{"/progress", "progress", "", "", true, false},
		{`/btw @"Dev One" question`, "btw", "Dev One", "question", true, false},
		{"/btw @dev @other why", "btw", "dev", "", true, true},
		{"/btw", "btw", "", "", true, true},
		{"/progress run task", "progress", "", "run task", true, true},
		{" > /btw why", "", "", "", false, false},
		{"`/btw why`", "", "", "", false, false},
		{"/btwx why", "", "", "", false, false},
	}
	for _, c := range cases {
		got, ok, err := ParseSideCommand(c.text)
		if ok != c.recognized || (err != "") != c.bad || got.Kind != c.kind || got.Target != c.target || !c.bad && got.Question != c.question {
			t.Errorf("%q: %+v %v %q", c.text, got, ok, err)
		}
	}
}
