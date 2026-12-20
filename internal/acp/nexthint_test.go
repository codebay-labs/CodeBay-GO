package acp

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExtractNextHint(t *testing.T) {
	cleaned, hint, ok := ExtractNextHint("已经完成修改。\n\n[[next:运行受影响的单测并构建应用]]", false)
	if !ok || hint != "运行受影响的单测并构建应用" || cleaned != "已经完成修改。" {
		t.Fatalf("basic = (%q, %q, %v)", cleaned, hint, ok)
	}

	cleaned, hint, ok = ExtractNextHint("搞定了\n[[NEXT：\"继续补齐边界测试\"]]", false)
	if !ok || hint != "继续补齐边界测试" || cleaned != "搞定了" {
		t.Fatalf("wide+case = (%q, %q, %v)", cleaned, hint, ok)
	}

	cleaned, hint, ok = ExtractNextHint("说明[[next:第一条]]中间[[next:最后一条]]结尾", false)
	if !ok || hint != "最后一条" || cleaned != "说明中间结尾" {
		t.Fatalf("inline+last = (%q, %q, %v)", cleaned, hint, ok)
	}

	codeSample := "```md\n[[next:代码块里不要提取]]\n```\n正文 `[[next:行内代码不要提取]]`"
	cleaned, hint, ok = ExtractNextHint(codeSample, false)
	if ok || hint != "" || cleaned != codeSample {
		t.Fatalf("code protected = (%q, %q, %v)", cleaned, hint, ok)
	}

	for _, tc := range []struct {
		in   string
		want string
	}{
		{"已完成。\n[[", "已完成。"},
		{"已完成。\n[[nex", "已完成。"},
		{"已完成。\n[[next:继续排查", "已完成。"},
		{"已完成。\n[[NEXT：继续", "已完成。"},
	} {
		got, h, f := ExtractNextHint(tc.in, true)
		if f || h != "" || got != tc.want {
			t.Fatalf("streaming %q = (%q, %q, %v), want (%q, \"\", false)", tc.in, got, h, f, tc.want)
		}
	}

	// Non-streaming must not swallow ordinary markdown brackets.
	plain := "结果如下：\n[1] 项目 A"
	if got, h, f := ExtractNextHint(plain, false); f || h != "" || got != plain {
		t.Fatalf("plain bracket = (%q, %q, %v)", got, h, f)
	}

	long := "已完成\n[[next:" + strings.Repeat("测", 150) + "]]"
	_, hint, ok = ExtractNextHint(long, false)
	if !ok || utf8.RuneCountInString(hint) != nextHintMaxRunes {
		t.Fatalf("truncate = len %d ok=%v", utf8.RuneCountInString(hint), ok)
	}
}

func TestNextHintInstructionHelpers(t *testing.T) {
	if got := AppendNextHintInstruction("   "); got != "   " {
		t.Fatalf("empty prompt modified: %q", got)
	}
	if got := AppendNextHintInstruction("/compact"); got != "/compact" {
		t.Fatalf("slash command modified: %q", got)
	}
	wrapped := AppendNextHintInstruction("帮我排查这个问题")
	if !strings.Contains(wrapped, NextHintMarker) {
		t.Fatalf("missing marker: %q", wrapped)
	}
	if got := StripNextHintInstruction(wrapped); got != "帮我排查这个问题" {
		t.Fatalf("strip roundtrip = %q", got)
	}
}
