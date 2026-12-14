package desktop

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
	"gorequest/internal/core"
	"gorequest/internal/desktop/uikit"
)

// GR59 flow inspection: the per-flow packet list, one packet's L3/L4 headers,
// a Hex/ASCII dump, the captured plaintext HTTP exchange, and the explicit
// "open an unsaved draft in Requests" handoff. The panel only occupies space
// while a flow is selected.

const (
	gr59InspectMaxPacketRows = 40
	gr59InspectMaxTextBytes  = 16 << 10
	gr59InspectMaxHeaders    = 100

	// gr61InspectStaggerMax bounds the packet-row entrance stagger: a full list
	// settles in at most gr61InspectStaggerMax*StaggerStep instead of delaying
	// its tail by the row count.
	gr61InspectStaggerMax = 10
)

// gr61StaggerOrder bounds a row's stagger position.
func gr61StaggerOrder(order int) int {
	if order < 0 {
		return 0
	}
	if order > gr61InspectStaggerMax {
		return gr61InspectStaggerMax
	}
	return order
}

// GR59CaptureOpenInRequests fills a new, unsaved request tab with the captured
// plaintext HTTP exchange and returns to the Requests page. It never writes the
// project or the request to disk.
func (a *App) GR59CaptureOpenInRequests() {
	ctrl := a.gr53Capture(false)
	if ctrl == nil || ctrl.destroyed || !ctrl.hasSelFlow {
		return
	}
	m := a.gr53CaptureMsg()
	ex := ctrl.flowExchange()
	if ex == nil {
		return
	}
	if a.ps == nil || a.ps.project == nil {
		a.status = m.InspectOpenNoProject
		return
	}
	ps := a.ps
	title := strings.TrimSpace(ex.Method + " " + ex.URL)
	if title == "" {
		title = strings.TrimSpace(ex.Host + ex.Path)
	}
	if title == "" {
		title = m.InspectTitle
	}
	title = truncateUTF8(title, 80)

	// The draft owns an in-memory RequestEntry only: it is never added to
	// ps.project.Requests and nothing is written until the user explicitly
	// saves the tab. An empty baseline makes SaveRequestPreserving create the
	// file only when that save happens.
	headers := make([]core.KV, 0, len(ex.RequestHeaders))
	for _, h := range ex.RequestHeaders {
		headers = append(headers, core.KV{Name: h.Name, Value: h.Value})
	}
	entry := &core.RequestEntry{
		Request: &core.Request{
			SchemaVersion: core.SupportedSchemaVersion,
			ID:            gr59CaptureDraftID(ps),
			Name:          title,
			Protocol:      core.ProtocolHTTP,
			HTTP: &core.HTTPDef{
				Method:  ex.Method,
				URL:     ex.URL,
				Headers: headers,
				Body:    gr59CaptureDraftBody(ex),
			},
		},
		RelPath: gr59CaptureDraftRelPath(ps, title),
	}
	tab := &Tab{
		Kind:     "request",
		Title:    title,
		Owner:    ps,
		Entry:    entry,
		RespSize: 320,
	}
	fillTabFromRequest(tab, entry, ps.project)
	tab.Dirty = true
	ps.tabs = append(ps.tabs, tab)
	ps.active = len(ps.tabs) - 1
	// A large detail window must close before leaving the capture page;
	// otherwise the overlay would survive the page switch.
	ctrl.inspectModalOpen = false
	if a.captureSelected() {
		a.GR53CaptureClose()
	}
	a.status = m.InspectOpenDraftStatus
}

// gr59CaptureDraftID returns a request id shaped capture-draft-<8 hex> that
// is not already used by the project in memory.
func gr59CaptureDraftID(ps *projectState) string {
	for i := 0; i < 32; i++ {
		var raw [4]byte
		if _, err := rand.Read(raw[:]); err != nil {
			break
		}
		id := "capture-draft-" + hex.EncodeToString(raw[:])
		if ps == nil || ps.project == nil || ps.project.Requests[id] == nil {
			return id
		}
	}
	seed := uint32(time.Now().UnixNano())
	for i := uint32(0); i < 1<<16; i++ {
		id := fmt.Sprintf("capture-draft-%08x", seed+i)
		if ps == nil || ps.project == nil || ps.project.Requests[id] == nil {
			return id
		}
	}
	return fmt.Sprintf("capture-draft-%08x", seed)
}

// gr59CaptureDraftRelPath picks an unused collections/ path so an explicit
// later save can never overwrite an existing request file.
func gr59CaptureDraftRelPath(ps *projectState, title string) string {
	base := core.Slug(title)
	rel := filepath.ToSlash(filepath.Join("collections", base+".request.yaml"))
	if ps == nil || ps.project == nil || ps.project.Store == nil {
		return rel
	}
	for i := 2; ps.project.Store.Exists(rel); i++ {
		rel = filepath.ToSlash(filepath.Join("collections", fmt.Sprintf("%s-%d.request.yaml", base, i)))
	}
	return rel
}

// gr59CaptureDraftBody converts the captured request body into the body type
// selected by gr59DraftBodyIndex, falling back to text when the captured bytes
// are not valid for that type.
func gr59CaptureDraftBody(ex *capture.HTTPExchange) *core.Body {
	if ex == nil || len(ex.RequestBody) == 0 {
		return nil
	}
	typ := core.BodyText
	if idx := gr59DraftBodyIndex(ex); idx >= 0 && idx < len(bodyTypes) {
		typ = bodyTypes[idx]
	}
	body, err := core.ParseBodyText(typ, string(ex.RequestBody))
	if err != nil || body == nil {
		body, _ = core.ParseBodyText(core.BodyText, string(ex.RequestBody))
	}
	return body
}

func gr59DraftBodyIndex(ex *capture.HTTPExchange) int {
	ct := ""
	for _, h := range ex.RequestHeaders {
		if strings.EqualFold(h.Name, "Content-Type") {
			ct = strings.ToLower(h.Value)
			break
		}
	}
	switch {
	case strings.Contains(ct, "json"):
		return indexOf(bodyTypes, core.BodyJSON)
	case strings.Contains(ct, "xml"):
		return indexOf(bodyTypes, core.BodyXML)
	default:
		return indexOf(bodyTypes, core.BodyText)
	}
}

// gr59RenderCaptureInspect renders the selected flow's detail panel. narrow
// tunes the docked compact layout; inModal sizes the same controls for the
// window-scaled detail sheet (larger packet, Hex and HTTP regions) without
// building a second control set.
func (a *App) gr59RenderCaptureInspect(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController, narrow bool, inModal bool) {
	if ctrl == nil || !ctrl.hasSelFlow {
		return
	}
	packetListMax := float32(120)
	overviewMax := float32(190)
	hexMax := float32(170)
	httpMax := float32(210)
	if inModal {
		packetListMax, overviewMax = 240, 320
		hexMax, httpMax = 340, 380
	}
	packets := ctrl.flowPackets()
	if q := strings.TrimSpace(ctrl.packetQuery); q != "" {
		packets = gr59FilterPackets(packets, capture.PacketFilter{Query: q, Limit: gr59InspectMaxPacketRows})
	}
	if len(packets) > gr59InspectMaxPacketRows {
		packets = packets[:gr59InspectMaxPacketRows]
	}
	exchange := ctrl.flowExchange()
	if exchange == nil && ctrl.packetTab == 2 {
		ctrl.packetTab = 0
	}
	selected := gr59InspectSelectedPacket(packets, ctrl)

	panel := ui.Column(c).FillWidth().Shrink(0).Gap(8).Padding(10).
		Background(p.Sidebar).Radius(8).BorderWidth(1).BorderColor(p.Hairline)
	switch {
	case inModal:
		// The sheet itself is viewport-scaled; the panel keeps its enlarged
		// internal regions and grows naturally (the sheet scrolls if needed).
		panel.MinHeight(420)
	case !narrow:
		panel.MaxHeight(480)
	}
	panel.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, m.InspectTitle).FontSize(13).FontWeight(700).TextColor(p.Text).SingleLine().Shrink(0)
					// Record copy sits beside the panel title; the tooltip names
					// the whole-record action so it never reads as a copy of the
					// target line below it.
					if _, ok := gr61CopyIconButton(c, p, m.InspectCopyRecord, false); ok {
						a.gr60CopyCaptureText(c, m, gr60FormatRecordCopy(m, ctrl.selFlow))
					}
				})
				target := ctrl.selFlow.Target
				if target == "" {
					target = m.TargetEmpty
				}
				sub := gr59RecordBadgeText(m, ctrl.selFlow) + " · " + target
				geo := a.gr60GeoForTarget(ctrl, ctrl.selFlow.Target)
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					// No Grow: the target copy icon sits right after the target
					// text (4–8 DIP), and the geo attribution follows the icon
					// instead of pushing it to the row's far edge.
					ui.Text(c, sub).Font("monospace").FontSize(11).TextColor(p.Muted).
						MinWidth(0).SingleLine().Ellipsis("…").Tooltip(sub)
					if _, ok := gr61CopyIconButton(c, p, m.InspectCopyTarget, false); ok {
						a.gr60CopyCaptureText(c, m, ctrl.selFlow.Target)
					}
					if geo != "" {
						ui.Text(c, "· "+geo).Font("monospace").FontSize(11).TextColor(p.Muted).
							Shrink(0).SingleLine()
					}
				})
			})
			if inModal {
				if uikit.ActionCursor(ui.Button(c, m.InspectDockBelow)).Clicked() {
					a.GR60CaptureSetInspectModal(false)
				}
			} else if uikit.ActionCursor(ui.Button(c, m.InspectOpenLarge)).Clicked() {
				a.GR60CaptureSetInspectModal(true)
			}
			if uikit.ActionCursor(ui.Button(c, m.InspectClose)).Clicked() {
				a.GR59CaptureCloseInspect()
			}
		})

		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, m.InspectPacketsTitle).FontSize(12).FontWeight(700).TextColor(p.Text).Shrink(0)
			ui.Text(c, fmt.Sprintf(m.InspectPacketsSummaryFmt, len(packets))).FontSize(11).TextColor(p.Muted).Shrink(0)
			uikit.TextInput(c, &ctrl.packetQuery).Grow(1).MinWidth(0).
				Placeholder(m.InspectSearchPlaceholder).Label(m.InspectSearchPlaceholder)
		})

		if len(packets) == 0 {
			hint := m.InspectNoPackets
			if gr59FlowIsEncrypted(ctrl.selFlow) {
				hint = m.InspectNoPacketsEncrypted
			}
			ui.Text(c, hint).FontSize(11).TextColor(p.Muted)
		} else {
			ui.Scroll(c).MaxHeight(packetListMax).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					for i := range packets {
						a.gr59RenderCapturePacketRow(c, p, m, ctrl, i, packets[i])
					}
				})
			})
		}

		if selected == nil {
			// A plaintext exchange can still be inspected when the flow has no
			// packet records (for example a proxy-captured exchange): overview
			// and hex need a packet, but the structured HTTP view does not.
			if exchange == nil {
				return
			}
			ctrl.packetTab = 2
			idx := 2
			entries := []uikit.TabEntry{
				{Label: m.InspectTabOverview, Disabled: true},
				{Label: m.InspectTabHex, Disabled: true},
				{Label: m.InspectTabHTTP},
			}
			seg, _ := uikit.Segments(c, p, &idx, entries)
			seg.FillWidth()
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Grow(1).Justify(ui.End).Children(func() {
					a.gr61RenderOpenInRequests(c, m)
				})
			})
			ui.Scroll(c).Key("gr59-inspect-page").MaxHeight(httpMax).FillWidth().Children(func() {
				uikit.TabContent(c, 2, func(int) { a.gr59RenderHTTPExchange(c, p, m, exchange) })
			})
			return
		}
		view := capture.ParsePacketView(*selected)
		entries := []uikit.TabEntry{
			{Label: m.InspectTabOverview},
			{Label: m.InspectTabHex},
			{Label: m.InspectTabHTTP, Disabled: exchange == nil},
		}
		idx := ctrl.packetTab
		if idx < 0 || idx >= len(entries) {
			idx = 0
		}
		if exchange == nil && idx == 2 {
			idx = 0
		}
		seg, changed := uikit.Segments(c, p, &idx, entries)
		seg.FillWidth()
		if changed {
			ctrl.packetTab = idx
		}
		tab := ctrl.packetTab
		if tab < 0 || tab >= len(entries) || (exchange == nil && tab == 2) {
			tab = 0
		}
		if exchange == nil {
			ui.Text(c, m.InspectNoHTTP).FontSize(11).TextColor(p.Muted)
		}
		// Per-tab controls stay outside the scrolling page (a control inside it
		// could scroll out of reach). The page Scroll carries an explicit key,
		// so it keeps its identity—and the scroll offset—when these rows come
		// and go.
		switch tab {
		case 1:
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				a.gr59RenderPacketHexToolbar(c, p, m, ctrl, view, selected)
			})
		case 2:
			if exchange != nil {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Grow(1).Justify(ui.End).Children(func() {
						a.gr61RenderOpenInRequests(c, m)
					})
				})
			}
		}
		maxHeight := overviewMax
		switch tab {
		case 1:
			maxHeight = hexMax
		case 2:
			maxHeight = httpMax
		}
		ui.Scroll(c).Key("gr59-inspect-page").MaxHeight(maxHeight).FillWidth().Children(func() {
			// TabContent builds only the selected page and fades/rises only when
			// the page identity changes, reusing the request workspace's switch
			// instead of a second animation stack.
			uikit.TabContent(c, tab, func(page int) {
				switch page {
				case 1:
					a.gr59RenderPacketHex(c, p, m, ctrl, view, selected)
				case 2:
					if exchange != nil {
						a.gr59RenderHTTPExchange(c, p, m, exchange)
					}
				default:
					a.gr59RenderPacketOverview(c, p, m, ctrl, view, selected)
				}
			})
		})
	})
}

// gr61RenderOpenInRequests draws the handoff action outside any scrolling
// exchange, so a long body can never push the only way into Requests out of
// reach (GR59 lesson).
func (a *App) gr61RenderOpenInRequests(c *ui.Context, m *gr53CaptureMessages) {
	if uikit.ActionCursor(ui.Button(c, m.InspectOpenInRequests).Disabled(a.ps == nil || a.ps.project == nil)).Clicked() {
		a.GR59CaptureOpenInRequests()
	}
}

func gr59InspectSelectedPacket(packets []capture.PacketRecord, ctrl *gr53CaptureController) *capture.PacketRecord {
	if len(packets) == 0 {
		return nil
	}
	if ctrl != nil && ctrl.hasSelPacket {
		for i := range packets {
			if packets[i].Seq == ctrl.selPacketSeq {
				return &packets[i]
			}
		}
	}
	return &packets[0]
}

func gr59FlowIsEncrypted(rec capture.Record) bool {
	if rec.Protocol == capture.CONNECT {
		return true
	}
	switch gr59RecordAppProto(rec) {
	case capture.AppHTTPS, capture.AppQUIC:
		return true
	default:
		return false
	}
}

func (a *App) gr59RenderCapturePacketRow(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController, idx int, pkt capture.PacketRecord) {
	selected := ctrl.hasSelPacket && ctrl.selPacketSeq == pkt.Seq
	// The key is the stable packet sequence, not the row position: refreshing
	// counters or the same list again never replays the entrance for every row,
	// while a newly captured packet still enters once.
	row := ui.Row(c).Key(fmt.Sprintf("gr59-pkt-%d", pkt.Seq)).FillWidth().Height(24).
		Padding(0, 6).Gap(6).AlignItems(ui.Center).Radius(4).
		Transition(uikit.RowTransition(gr61StaggerOrder(idx)))
	if uikit.ActionCursor(row).Clicked() {
		a.GR59CaptureSelectPacket(pkt.Seq)
	}
	bg := ui.Transparent
	switch {
	case selected:
		bg = p.Hover
	case row.Pressed():
		bg = p.Press
	case row.Hovered():
		bg = p.Hover
	}
	row.Background(row.AnimateColor("gr59-pkt-bg", bg, uikit.AnimHoverRow))
	timeText := m.TimeUnknown
	if !pkt.Timestamp.IsZero() {
		timeText = pkt.Timestamp.Local().Format("15:04:05.000")
	}
	dir := "—"
	switch pkt.Direction {
	case capture.DirUp:
		dir = m.UpPrefix
	case capture.DirDown:
		dir = m.DownPrefix
	}
	size := pkt.TotalLen
	if size <= 0 {
		size = pkt.CapturedLen
	}
	extra := gr59TCPFlagsText(pkt.TCPFlags)
	if extra == "" || pkt.L4Proto != capture.TCP {
		extra = pkt.Summary
	}
	if extra == "" {
		extra = gr59PacketAppLabel(m, pkt)
	}
	row.Children(func() {
		ui.Text(c, fmt.Sprintf("#%d", pkt.Seq)).Font("monospace").FontSize(11).TextColor(p.Faint).Width(52).SingleLine()
		ui.Text(c, dir).Font("monospace").FontSize(11).TextColor(p.Muted).Width(18).SingleLine()
		ui.Text(c, timeText).Font("monospace").FontSize(11).TextColor(p.Muted).Width(88).SingleLine()
		ui.Text(c, fmt.Sprintf("%d B", size)).Font("monospace").FontSize(11).TextColor(p.Muted).Width(56).SingleLine()
		ui.Text(c, gr59PacketAppLabel(m, pkt)).Font("monospace").FontSize(11).FontWeight(700).TextColor(p.Text).Width(52).SingleLine()
		ui.Text(c, extra).Font("monospace").FontSize(11).TextColor(p.Muted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
	})
}

func gr59PacketAppLabel(m *gr53CaptureMessages, pkt capture.PacketRecord) string {
	if pkt.AppProto != capture.AppUnknown {
		return gr59AppProtoText(m, pkt.AppProto)
	}
	return gr53CaptureProtocolLabel(pkt.L4Proto)
}

func gr59TCPFlagsText(flags uint8) string {
	var parts []string
	for _, f := range []struct {
		bit  uint8
		name string
	}{
		{0x01, "FIN"}, {0x02, "SYN"}, {0x04, "RST"}, {0x08, "PSH"},
		{0x10, "ACK"}, {0x20, "URG"}, {0x40, "ECE"}, {0x80, "CWR"},
	} {
		if flags&f.bit != 0 {
			parts = append(parts, f.name)
		}
	}
	return strings.Join(parts, ",")
}

func (a *App) gr59RenderPacketOverview(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController, view capture.PacketView, pkt *capture.PacketRecord) {
	group := func(title string) {
		ui.Text(c, title).FontSize(11).FontWeight(700).TextColor(p.Text)
	}
	field := func(label, value string) {
		if strings.TrimSpace(value) == "" {
			return
		}
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label).Width(96).FontSize(11).TextColor(p.Faint).SingleLine().Shrink(0)
			ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, value).Font("monospace").FontSize(11).TextColor(p.Text).
					MinWidth(0).Ellipsis("…").SingleLine().Tooltip(value)
				// The icon follows the value's real width (4–8 DIP away): a long
				// value ellipsizes while the 26 DIP target never shrinks, and a
				// short value never leaves a wide strip of identical buttons.
				if _, ok := gr61CopyIconButton(c, p, m.InspectCopyValue+" "+label, false); ok {
					a.gr60CopyCaptureText(c, m, value)
				}
			})
		})
	}
	ui.Column(c).FillWidth().Gap(3).Children(func() {
		group(m.InspectIPv4Title)
		if view.HasIPv4 {
			field("Src", view.IPSrc)
			field("Dst", view.IPDst)
			field("TTL", fmt.Sprintf("%d", view.IPTTL))
			field("ID", fmt.Sprintf("%d", view.IPID))
			field("Proto", fmt.Sprintf("%d", view.IPProto))
			field("Length", fmt.Sprintf("%d / %d", view.IPTotalLen, view.TotalLen))
		} else {
			field("Src", firstNonEmpty(view.Src, pkt.Src))
			field("Dst", firstNonEmpty(view.Dst, pkt.Dst))
			field("Proto", gr53CaptureProtocolLabel(pkt.L4Proto))
			field("Length", fmt.Sprintf("%d / %d", view.CapturedLen, view.TotalLen))
		}
		// Direction-independent endpoint attribution: each side that is a
		// public IP present in the local database gets its own line, so a
		// packet's remote peer is covered in both directions.
		if geo := a.gr60GeoForTarget(ctrl, firstNonEmpty(view.IPSrc, view.Src, pkt.Src)); geo != "" {
			field(m.GeoSourceLabel, geo)
		}
		if geo := a.gr60GeoForTarget(ctrl, firstNonEmpty(view.IPDst, view.Dst, pkt.Dst)); geo != "" {
			field(m.GeoDestinationLabel, geo)
		}

		if view.HasTCP || pkt.L4Proto == capture.TCP {
			group(m.InspectTCPTitle)
			ports := ""
			if view.HasTCP {
				ports = fmt.Sprintf("%d → %d", view.TCPSrcPort, view.TCPDstPort)
			} else {
				ports = firstNonEmpty(pkt.Src, "—") + " → " + firstNonEmpty(pkt.Dst, "—")
			}
			field("Ports", ports)
			flags := view.TCPFlagsText
			if flags == "" {
				flags = gr59TCPFlagsText(pkt.TCPFlags)
			}
			field("Flags", flags)
			seq, ack := view.TCPSeq, view.TCPAck
			if !view.HasTCP {
				seq, ack = pkt.TCPSeq, pkt.TCPAck
			}
			if seq != 0 {
				field("Seq", fmt.Sprintf("%d", seq))
			}
			if ack != 0 {
				field("Ack", fmt.Sprintf("%d", ack))
			}
			window := view.TCPWindow
			if !view.HasTCP {
				window = pkt.TCPWindow
			}
			if window != 0 {
				field("Window", fmt.Sprintf("%d", window))
			}
		}

		if view.HasUDP || pkt.L4Proto == capture.UDP {
			group(m.InspectUDPTitle)
			if view.HasUDP {
				field("Ports", fmt.Sprintf("%d → %d", view.UDPSrcPort, view.UDPDstPort))
				field("Length", fmt.Sprintf("%d", view.UDPLen))
			} else {
				field("Ports", firstNonEmpty(pkt.Src, "—")+" → "+firstNonEmpty(pkt.Dst, "—"))
			}
		}

		group(m.InspectSniffTitle)
		sniff := view.Sniff
		if sniff == nil {
			sniff = ctrl.selFlow.Sniff
		}
		if sniff == nil && pkt.AppProto != capture.AppUnknown {
			sniff = &capture.SniffInfo{Proto: pkt.AppProto}
		}
		if sniff == nil {
			ui.Text(c, m.InspectSniffNone).FontSize(11).TextColor(p.Muted)
		} else {
			field("Protocol", gr59AppProtoText(m, sniff.Proto))
			field("Version", sniff.Version)
			field("SNI", sniff.SNI)
			field("ALPN", sniff.ALPN)
			field("Host", sniff.Host)
			if sniff.Method != "" || sniff.Path != "" {
				field("HTTP", strings.TrimSpace(sniff.Method+" "+sniff.Path))
			}
			field("DNS", strings.TrimSpace(sniff.DNSType+" "+sniff.DNSQuery))
			field("Summary", sniff.Summary)
		}
	})
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// gr59RenderPacketHexToolbar draws the Hex mode switch and the two independent
// copy actions. They stay outside the page Scroll so scrolling a long dump
// never hides them. Copied text is built only after a real click; the disabled
// state uses cheap length checks.
func (a *App) gr59RenderPacketHexToolbar(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController, view capture.PacketView, pkt *capture.PacketRecord) {
	labels := []string{m.InspectHexRaw, m.InspectHexPayload, m.InspectHexText}
	idx := gr61HexModeIndex(ctrl.hexMode, len(labels))
	entries := make([]uikit.TabEntry, 0, len(labels))
	for _, label := range labels {
		entries = append(entries, uikit.TabEntry{Label: label})
	}
	seg, changed := uikit.Segments(c, p, &idx, entries)
	seg.Grow(1).MinWidth(0)
	if changed {
		ctrl.hexMode = idx
	}
	// Copy Hex is the complete captured packet, independent of the view above;
	// Copy Text is the payload as text (Hex when binary).
	hexDisabled := pkt == nil || len(pkt.Raw) == 0
	if _, ok := gr61CopyIconButton(c, p, m.InspectCopyHex, hexDisabled); ok {
		if full := gr59PacketHexText(view, pkt, 0); full != "" {
			a.gr60CopyCaptureText(c, m, full)
		}
	}
	textDisabled := len(gr59PacketPayload(view, pkt)) == 0
	if _, ok := gr61CopyIconButton(c, p, m.InspectCopyText, textDisabled); ok {
		if text := gr60PayloadCopyText(view, pkt); text != "" {
			a.gr60CopyCaptureText(c, m, text)
		}
	}
}

// gr61HexModeIndex clamps the Hex mode to the entries drawn.
func gr61HexModeIndex(idx, n int) int {
	if idx < 0 || idx >= n {
		return 0
	}
	return idx
}

// gr59RenderPacketHex draws the dump of the selected Hex mode. The page Scroll
// belongs to the caller, so switching modes keeps the same scroll region; the
// secondary Raw/Payload/Text switch uses the shared TabContent transition.
func (a *App) gr59RenderPacketHex(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController, view capture.PacketView, pkt *capture.PacketRecord) {
	mode := gr61HexModeIndex(ctrl.hexMode, 3)
	// Only the chosen mode is built, so rapid Raw/Payload/Text switches
	// retarget one fade/rise instead of stacking dumps.
	uikit.TabContent(c, mode, func(mode int) {
		text := gr59PacketHexText(view, pkt, mode)
		if text == "" {
			ui.Text(c, m.InspectHexEmpty).FontSize(11).TextColor(p.Muted)
			return
		}
		ui.Text(c, text).Font("monospace").FontSize(11).TextColor(p.Text)
	})
}

// gr59PacketHexText returns the dump for the selected mode. The parsed view's
// preformatted dump wins; the frozen FormatHexDump is the fallback, and a local
// formatter keeps the tab usable before the backend registration lands.
func gr59PacketHexText(view capture.PacketView, pkt *capture.PacketRecord, mode int) string {
	if pkt == nil {
		return ""
	}
	switch mode {
	case 1:
		if view.PayloadHex != "" {
			return view.PayloadHex
		}
		data := gr59PacketPayload(view, pkt)
		if out := capture.FormatHexDump(data); out != "" {
			return out
		}
		return gr59HexDump(data)
	case 2:
		if view.PayloadText != "" {
			return gr59TruncateInspectText(view.PayloadText)
		}
		return gr59TruncateInspectText(gr59SanitizeText(gr59PacketPayload(view, pkt)))
	default:
		if view.RawHex != "" {
			return view.RawHex
		}
		if out := capture.FormatHexDump(pkt.Raw); out != "" {
			return out
		}
		return gr59HexDump(pkt.Raw)
	}
}

func gr59PacketPayload(view capture.PacketView, pkt *capture.PacketRecord) []byte {
	if pkt == nil || len(pkt.Raw) == 0 {
		return nil
	}
	off := view.PayloadOffset
	if !view.HasIPv4 && !view.HasTCP && !view.HasUDP && view.PayloadLen == 0 {
		off = pkt.PayloadOffset
	}
	if off < 0 || off > len(pkt.Raw) {
		off = pkt.PayloadOffset
	}
	if off < 0 || off > len(pkt.Raw) {
		off = 0
	}
	return pkt.Raw[off:]
}

func gr59TruncateInspectText(s string) string {
	if len(s) <= gr59InspectMaxTextBytes {
		return s
	}
	return truncateUTF8(s, gr59InspectMaxTextBytes) + "\n…"
}

// gr59SanitizeText turns arbitrary payload bytes into displayable text while
// preserving newlines, tabs and valid UTF-8 runes.
func gr59SanitizeText(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	s := strings.ToValidUTF8(string(data), ".")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteRune(r)
		case r >= 0x20 && r != 0x7f:
			b.WriteRune(r)
		default:
			b.WriteByte('.')
		}
	}
	return b.String()
}

// gr59HexDump is the local Wireshark-style fallback used only while the frozen
// capture.FormatHexDump hook is not registered.
func gr59HexDump(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	var b strings.Builder
	for off := 0; off < len(data); off += 16 {
		end := min(off+16, len(data))
		fmt.Fprintf(&b, "%08x  ", off)
		for i := 0; i < 16; i++ {
			if off+i < end {
				fmt.Fprintf(&b, "%02X ", data[off+i])
			} else {
				b.WriteString("   ")
			}
			if i == 7 {
				b.WriteByte(' ')
			}
		}
		b.WriteString(" ")
		for i := off; i < end; i++ {
			ch := data[i]
			if ch >= 32 && ch < 127 {
				b.WriteByte(ch)
			} else {
				b.WriteByte('.')
			}
		}
		if end < len(data) {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func (a *App) gr59RenderHTTPExchange(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ex *capture.HTTPExchange) {
	section := func(title string) {
		ui.Text(c, title).FontSize(11).FontWeight(700).TextColor(p.Text)
	}
	headers := func(list []capture.HTTPHeader) {
		if len(list) > gr59InspectMaxHeaders {
			list = list[:gr59InspectMaxHeaders]
		}
		for _, h := range list {
			line := h.Name + ": " + h.Value
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, line).Font("monospace").FontSize(11).TextColor(p.Muted).
					MinWidth(0).Ellipsis("…").SingleLine().Tooltip(line)
				// Copy the raw value of this header occurrence; duplicate header
				// names and their order are preserved because each row copies
				// only its own value. The icon carries the header name, so a
				// long value truncates but the action stays distinguishable.
				if _, ok := gr61CopyIconButton(c, p, m.InspectCopyValue+" "+h.Name, false); ok {
					a.gr60CopyCaptureText(c, m, h.Value)
				}
			})
		}
	}
	body := func(data []byte, truncated bool) {
		if len(data) > 0 {
			ui.Text(c, gr59TruncateInspectText(gr59SanitizeText(data))).Font("monospace").FontSize(11).TextColor(p.Text)
		}
		if truncated {
			ui.Text(c, fmt.Sprintf(m.InspectBodyTruncatedFmt, formatByteSize(capture.MaxHTTPBodyCaptureBytes))).
				FontSize(11).TextColor(p.Warning)
		}
	}
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, m.InspectHTTPTitle).FontSize(11).FontWeight(700).TextColor(p.Text).
				MinWidth(0).SingleLine()
			if _, ok := gr61CopyIconButton(c, p, m.InspectCopyRequest, false); ok {
				a.gr60CopyCaptureText(c, m, gr60FormatHTTPRequestCopy(m, ex))
			}
		})
		section(m.InspectRequestLine)
		line := strings.TrimSpace(ex.Method + " " + firstNonEmpty(ex.Path, ex.URL) + " " + ex.Proto)
		if line != "" {
			ui.Text(c, line).Font("monospace").FontSize(11).TextColor(p.Text)
		}
		section(m.InspectRequestHeaders)
		headers(ex.RequestHeaders)
		section(m.InspectRequestBody)
		body(ex.RequestBody, ex.RequestTruncated)

		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, m.InspectResponseStatus).FontSize(11).FontWeight(700).TextColor(p.Text).
				MinWidth(0).SingleLine()
			if _, ok := gr61CopyIconButton(c, p, m.InspectCopyResponse, false); ok {
				a.gr60CopyCaptureText(c, m, gr60FormatHTTPResponseCopy(m, ex))
			}
		})
		status := strings.TrimSpace(fmt.Sprintf("%d %s", ex.StatusCode, ex.StatusText))
		if status != "" {
			ui.Text(c, status).Font("monospace").FontSize(11).TextColor(p.Text)
		}
		section(m.InspectResponseHeaders)
		headers(ex.ResponseHeaders)
		section(m.InspectResponseBody)
		body(ex.ResponseBody, ex.ResponseTruncated)
	})
}
