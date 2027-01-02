package app

import (
	"fmt"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

func TestChannelMarkdownTableWidthAllocation(t *testing.T) {
	p, m := []float32{46, 350, 350}, []float32{46, 112, 112}
	for _, available := range []float32{180, 280, 580, 800} {
		w := channelTableWidths(p, m, available)
		var total float32
		for i, x := range w {
			if x < m[i] {
				t.Fatalf("unreadable column %v", w)
			}
			total += x
		}
		if math.Abs(float64(total-max(available, 270))) > .01 {
			t.Fatalf("width=%.1f available=%.1f", total, available)
		}
		if w[0] > w[1]/2 {
			t.Fatalf("identifier becomes too wide: %v", w)
		}
	}
}

func channelTableRect(t *testing.T, tt *ui.Tester) ui.AccessInfo {
	t.Helper()
	for _, item := range tt.AccessAll() {
		if item.Role == ui.RoleTable && item.Bounds.W > 0 {
			return item
		}
	}
	t.Fatal("rendered table missing", tt.Texts())
	return ui.AccessInfo{}
}
func TestChannelMarkdownTableFillsThenScrolls(t *testing.T) {
	a, ch, _, _ := policyTestApp(t, nil)
	const raw = "| 编号 | 测试场景与操作 | 预期结果 |\n| --- | --- | --- |\n| L01 | 核对搜索体验，保留用户输入并展示完整处理结果 | 单次生成任务，展示链接 [查看](https://example.test) 和 `search.ts` |\n| L02 | 文件选择器 | **完成** |"
	width := ui.NewSignal(float32(640))
	var routedLink string
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(width.Get), style.MinWidth(0)).Children(func() {
			opts := a.channelMarkdownOptions(ch, ch.Topics[0], 999)
			opts.OnLink = func(url string) bool { routedLink = url; return true }
			markdown.View(raw, opts).Style(style.Width(style.Fill), style.FontWeight(channelReadingWeight))
		})
	}, 900, 500)
	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	table := channelTableRect(t, tt)
	if math.Abs(float64(table.UnclippedBounds.W-640)) > 3 {
		t.Fatalf("table did not fill available space: %+v", table)
	}
	if a.scrollState("channel-md-table:999:0").MaxX() > 1 {
		t.Fatal("fitting table must not scroll horizontally")
	}
	if !tt.HasText("search.ts") || !tt.HasText("完成") || !tt.HasText("查看") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("查看"); err != nil || routedLink != "https://example.test" {
		t.Fatalf("table link lost: %v %q", err, routedLink)
	}
	// The entire source table remains available on its own context menu.
	tt.RightClickAt(ui.Point{X: table.Bounds.X + table.Bounds.W - 4, Y: table.Bounds.Y + table.Bounds.H - 4})
	if err := tt.ChooseMenuItem("复制整张表格"); err != nil {
		t.Fatal(err)
	}
	if tt.Clipboard() != raw {
		t.Fatalf("copy lost source table: %q", tt.Clipboard())
	}
	width.Set(390)
	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	table = channelTableRect(t, tt)
	if math.Abs(float64(table.UnclippedBounds.W-390)) > 3 {
		t.Fatalf("table did not resize: %+v", table)
	}
	// Many columns push minimum readable width beyond the viewport.
	var header, row, separator []string
	for i := 1; i <= 10; i++ {
		header = append(header, fmt.Sprintf("列标题 %d", i))
		row = append(row, fmt.Sprintf("字段 %d：较长的内容需要合理保持可读性", i))
		separator = append(separator, "---")
	}
	wide := strings.Join([]string{"|" + strings.Join(header, "|") + "|", "|" + strings.Join(separator, "|") + "|", "|" + strings.Join(row, "|") + "|"}, "\n")
	tt = ui.NewTester(func() {
		ui.Column().Style(style.Width(440)).Children(func() {
			markdown.View(wide, a.channelMarkdownOptions(ch, ch.Topics[0], 1000)).Style(style.Width(style.Fill))
		})
	}, 900, 500)
	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	table = channelTableRect(t, tt)
	if table.UnclippedBounds.W <= 440 || table.Bounds.W > 442 {
		t.Fatalf("wide table should scroll only inside the viewport: %+v", table)
	}
	state := a.scrollState("channel-md-table:1000:0")
	if state.MaxX() < 600 {
		t.Fatalf("scrollable width missing: %.1f", state.MaxX())
	}
	tt.Scroll(ui.Point{X: table.Bounds.X + 200, Y: table.Bounds.Y + 30}, 1000, 0)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	last, ok := tt.AccessByRole(ui.RoleColumnHeader, "列标题 10")
	if !ok || last.Bounds.W <= 0 || state.X() <= 0 {
		t.Fatalf("horizontal scrolling cannot reach last column: X=%.1f header=%+v", state.X(), last)
	}
}

func TestChannelMarkdownTableNativeCard(t *testing.T) {
	a, ch, _, dev := policyTestApp(t, nil)
	top := ch.Topics[0]
	a.palette = Dark()
	a.appearance = "dark"
	msg := channels.Message{ID: 3, ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: dev.ID, SenderName: dev.Label(), Status: channels.MessageDone,
		Text: "以下为测试矩阵：\n\n| 编号 | 测试场景与操作 | 预期结果 |\n| --- | --- | --- |\n| L01 | 创建即时执行计划，跟踪队列、Worker 和任务派发 | 单次生成任务，完整进入处理流程 |\n| L02 | 写入历史单，触发灰度查询 | 正确迁入 `sample_items`，标签及属性一致 |\n| L03 | 迁移完成确认旧记录清理，切换兼容回滚版本 | 已迁移项仍可读取，禁止产生空档案 |\n| L04 | 新旧集合同时存在 `id` 和 `open_id` | 优先命中 open_id，不覆盖有效标签 |\n| L05 | 对灰度与非灰度执行相同筛选 | 分别命中不同映射表，归一化结果一致 |"}
	{
		tt := ui.NewTester(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(22), style.Background(a.palette.Canvas)).Children(func() { a.channelReadingCard(ch, top, channelDisplayRow{msg: msg}, channelMembersSig(ch)) })
		}, 1120, 660)
		tt.SetDark(true)
		tt.Advance(100 * time.Millisecond)
		tt.Frame()
		table := channelTableRect(t, tt)
		if table.Bounds.W < 640 {
			t.Fatalf("native card table narrow: %+v", table)
		}
		if dir := os.Getenv("CODEBAY_SAGE_CAPTURE"); dir != "" {
			f, e := os.Create(filepath.Join(dir, "crew-table-fit-dark.png"))
			if e != nil {
				t.Fatal(e)
			}
			defer f.Close()
			if e = png.Encode(f, tt.Image()); e != nil {
				t.Fatal(e)
			}
		}
	}
}

func TestChannelMarkdownTableStreamingFinish(t *testing.T) {
	a, ch, _, _ := policyTestApp(t, nil)
	src := ui.NewSignal("| 项目 | 说明 |\n| --- | --- |\n| A | 初版内容")
	done := ui.NewSignal(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(640)).Children(func() {
			markdown.Stream(src, done, a.channelMarkdownOptions(ch, ch.Topics[0], 1001)).Style(style.Width(style.Fill))
		})
	}, 800, 500)
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	src.Set(src.Peek() + " |\n| B | 完成后有足够空间展示完整内容 |")
	done.Set(true)
	tt.Advance(800 * time.Millisecond)
	tt.Frame()
	table := channelTableRect(t, tt)
	if math.Abs(float64(table.UnclippedBounds.W-640)) > 3 {
		t.Fatalf("finished streaming table did not fit: %+v", table)
	}
}
