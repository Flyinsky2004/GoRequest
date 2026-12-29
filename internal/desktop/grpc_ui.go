package desktop

import (
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"google.golang.org/grpc/metadata"

	"gorequest/internal/desktop/uikit"
)

func (a *App) gr65GrpcModal(c *ui.Context, t *ui.Theme) {
	st := a.gr65Grpc
	if st == nil {
		return
	}
	tr := a.gr65GrpcText
	open := true
	ui.Modal(c, &open, func() {
		w, h := c.Size()
		ui.Column(c).Width(min(720, w-80)).Height(min(650, h-80)).Gap(8).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, tr("gRPC 调试器", "gRPC Debugger")).Bold().Grow(1).SingleLine()
				label := fmt.Sprintf(tr("响应 (%d)", "Response (%d)"), len(st.result.Messages))
				if st.showResult {
					label = tr("请求", "Request")
				}
				if uikit.ActionCursor(ui.Button(c, label)).Clicked() {
					st.showResult = !st.showResult
				}
				if uikit.ActionCursor(ui.Button(c, a.msg().Close).Label(tr("关闭 gRPC 调试器", "Close gRPC debugger"))).Clicked() {
					open = false
				}
			})
			if st.showResult {
				a.gr65GrpcOutput(c, st)
			} else {
				ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
					ui.Column(c).FillWidth().Gap(7).Children(func() { a.gr65GrpcForm(c, st) })
				})
			}
			color := t.TextMuted
			if st.err != nil {
				color = t.Danger
			}
			ui.Text(c, a.gr65GrpcStatus(st)).TextColor(color).FontSize(12).FillWidth().Shrink(0)
			ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(6).Shrink(0).Children(func() {
				a.gr65GrpcControls(c, st)
			})
		})
	})
	if !open {
		a.gr65GrpcClose()
	}
}

func (a *App) gr65GrpcForm(c *ui.Context, st *gr65GrpcState) {
	tr := a.gr65GrpcText
	busy := st.running != nil
	field := func(label string, value *string, hint string) bool {
		return ui.TextInput(c, value).Label(label).Placeholder(hint).Disabled(busy).Grow(1).MinWidth(0).Changed()
	}
	ui.Text(c, tr("服务地址 · 默认验证 TLS", "Target · TLS verification on by default")).Bold()
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		if field(tr("服务地址", "Target"), &st.target, "localhost:50051") {
			st.gr65GrpcInvalidate(st.remote)
		}
		ui.Text(c, tr("时限 (秒)", "Deadline (s)")).FontSize(12)
		if ui.TextInput(c, &st.deadline).Label(tr("时限", "Deadline")).Width(60).Disabled(busy).Changed() {
			st.gr65GrpcInvalidate(false)
		}
	})
	if uikit.ActionCursor(ui.Checkbox(c, &st.plain, tr("使用明文连接（仅回环）", "Plaintext (loopback only)")).Disabled(busy)).Changed() {
		st.gr65GrpcInvalidate(st.remote)
	}
	ui.Text(c, tr("元数据 · 每行 key: value，-bin 使用 Base64", "Metadata · key: value per line, base64 for -bin")).FontSize(12)
	if ui.TextArea(c, &st.metadata).Height(54).FillWidth().Label(tr("元数据", "Metadata")).Disabled(busy).Changed() {
		st.gr65GrpcInvalidate(false)
	}
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, tr("服务定义", "Service definition")).Bold().Grow(1)
		if uikit.ActionCursor(ui.Button(c, tr("查询 Reflection", "Reflect")).Disabled(busy)).Clicked() {
			a.gr65GrpcStart(gr65GrpcReflect, false)
		}
	})
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, ".gorequest/").FontSize(12)
		if field(tr("Proto 路径", "Proto path"), &st.proto, "api/service.proto") {
			st.gr65GrpcInvalidate(!st.remote)
		}
		if uikit.ActionCursor(ui.Button(c, tr("加载 Proto", "Load proto")).Disabled(busy)).Clicked() {
			a.gr65GrpcStart(gr65GrpcLoad, false)
		}
	})
	if st.schema == nil {
		return
	}
	source := tr("本地 Proto", "Local proto")
	if st.remote {
		source = "Reflection"
	}
	ui.Text(c, source+" · "+tr("服务与方法", "Service and method")).FontSize(12)
	if uikit.ActionCursor(ui.Select(c, &st.method, st.paths).FillWidth().Disabled(busy)).Changed() {
		st.gr65GrpcInvalidate(false)
	}
	method, ok := st.schema.Lookup(st.method)
	if !ok {
		return
	}
	mode := "Unary"
	switch {
	case method.ClientStreaming && method.ServerStreaming:
		mode = tr("双向流", "Bidirectional streaming")
	case method.ClientStreaming:
		mode = tr("客户端流", "Client streaming")
	case method.ServerStreaming:
		mode = tr("服务端流", "Server streaming")
	}
	hint := tr("单条 JSON", "One JSON document")
	if method.ClientStreaming {
		hint = tr("每行一条 JSON", "One JSON document per line")
	}
	ui.Text(c, mode+" · "+hint).Bold()
	if ui.TextArea(c, &st.body).Font("monospace").Label(tr("请求消息", "Request messages")).Height(128).FillWidth().Disabled(busy && st.more == nil).Changed() && !busy {
		st.gr65GrpcInvalidate(false)
	}
	if method.ClientStreaming {
		if uikit.ActionCursor(ui.Checkbox(c, &st.manual, tr("保持发送端打开，手动半关闭", "Keep open for more sends and manual half-close")).Disabled(busy)).Changed() {
			st.gr65GrpcInvalidate(false)
		}
	}
}

func (a *App) gr65GrpcControls(c *ui.Context, st *gr65GrpcState) {
	tr := a.gr65GrpcText
	if st.running != nil {
		if st.more != nil {
			if uikit.ActionCursor(ui.Button(c, tr("再发送", "Send more")).Disabled(st.showResult)).Clicked() {
				select {
				case st.more <- st.body:
					st.err = nil
				default:
					st.err = gr65GrpcPending
				}
			}
			if uikit.ActionCursor(ui.Button(c, tr("半关闭", "Half-close"))).Clicked() {
				close(st.more)
				st.err = nil
				st.more = nil
			}
		}
		if uikit.ActionCursor(ui.Button(c, a.msg().Cancel)).Clicked() {
			st.cancel()
			st.more = nil
		}
		return
	}
	if st.confirm != nil {
		if uikit.ActionCursor(ui.Button(c, a.msg().Cancel)).Clicked() {
			st.gr65GrpcInvalidate(false)
			return
		}
		if uikit.ActionCursor(uikit.PrimaryButton(c, tr("确认本次连接", "Confirm once"))).Clicked() {
			a.gr65GrpcStart(st.action, true)
		}
		return
	}
	label := tr("调用", "Call")
	if st.schema != nil {
		if m, ok := st.schema.Lookup(st.method); ok && m.ClientStreaming && !st.manual {
			label = tr("发送并半关闭", "Send and half-close")
		}
	}
	if uikit.ActionCursor(uikit.PrimaryButton(c, label).Disabled(st.schema == nil || st.showResult)).Clicked() {
		a.gr65GrpcStart(gr65GrpcCall, false)
	}
}

func gr65GrpcMetadata(title string, md metadata.MD) string {
	var keys []string
	for k := range md {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out strings.Builder
	out.WriteString(title)
	for _, k := range keys {
		for _, v := range md[k] {
			fmt.Fprintf(&out, "\n%s: %s", k, v)
		}
	}
	return out.String()
}

func (a *App) gr65GrpcOutput(c *ui.Context, st *gr65GrpcState) {
	tr := a.gr65GrpcText
	r := st.result
	count := len(r.Messages)
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, fmt.Sprintf(tr("消息 %d / %d", "Message %d / %d"), min(st.index+1, count), count)).Grow(1)
		if uikit.ActionCursor(ui.Button(c, tr("上一条", "Previous")).Disabled(st.index == 0)).Clicked() {
			st.index--
		}
		if uikit.ActionCursor(ui.Button(c, tr("下一条", "Next")).Disabled(st.index+1 >= count)).Clicked() {
			st.index++
		}
	})
	hdr := gr65GrpcMetadata(tr("初始元数据", "Initial metadata"), r.Headers)
	trailer := gr65GrpcMetadata(tr("尾部元数据", "Trailers"), r.Trailers)
	var body string
	if st.index >= 0 && st.index < count {
		body = r.Messages[st.index]
	}
	ui.TextArea(c, &hdr).ReadOnly(true).Height(68).FillWidth().Label("gRPC headers")
	ui.TextArea(c, &body).ReadOnly(true).Grow(1).MinHeight(0).FillWidth().Font("monospace").Label("gRPC JSON")
	ui.TextArea(c, &trailer).ReadOnly(true).Height(68).FillWidth().Label("gRPC trailers")
}
