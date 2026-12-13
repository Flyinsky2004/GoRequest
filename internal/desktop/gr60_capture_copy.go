package desktop

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
)

// GR60 clipboard actions for capture records, packets and HTTP exchanges. The
// copied text always comes from the captured data, never from a label or an
// ellipsized UI string. Binary bodies are copied as Hex; record summaries never
// include payload bytes, which require an explicit request/response copy.

// gr60CopyCaptureText sends text through the same clipboard path used by the
// diagnostics copy (including the test hook) and reports success or failure
// visibly. Content is never logged.
func (a *App) gr60CopyCaptureText(c *ui.Context, m *gr53CaptureMessages, text string) bool {
	if a == nil {
		return false
	}
	ok := false
	if text != "" {
		ctrl := a.gr53Capture(false)
		switch {
		case ctrl != nil && ctrl.writeClipboardFn != nil:
			ok = ctrl.writeClipboardFn(c, text)
		case c != nil:
			c.WriteClipboard(text)
			ok = true
		}
	}
	if ok {
		a.status = a.msg().Copied
		a.notifyCopied(text)
		return true
	}
	a.status = m.CopyFailed
	a.notifyError(m.CopyFailed, "")
	return false
}

// gr60FormatRecordCopy renders one flow record as copyable text. Payload bytes
// are deliberately absent: metadata only, as shown in the list row.
func gr60FormatRecordCopy(m *gr53CaptureMessages, rec capture.Record) string {
	lines := make([]string, 0, 10)
	if !rec.Started.IsZero() {
		lines = append(lines, rec.Started.Local().Format(time.RFC3339))
	}
	lines = append(lines, gr59RecordBadgeText(m, rec))
	if rec.Target != "" {
		lines = append(lines, rec.Target)
	}
	lines = append(lines, m.ExitTagPrefix+gr53CaptureExitLabel(m, rec.Exit))
	lines = append(lines, formatDuration(rec.Duration))
	lines = append(lines, fmt.Sprintf("%s %s  %s %s", m.UpPrefix,
		formatByteSize(rec.UpBytes), m.DownPrefix, formatByteSize(rec.DownBytes)))
	if rec.StatusCode >= 100 && rec.StatusCode <= 599 {
		lines = append(lines, fmt.Sprintf(m.ResultHTTPFmt, rec.StatusCode))
	}
	if rec.Error != nil {
		lines = append(lines, gr53CaptureRowErrorLabel(m, rec.Error))
	}
	if rec.Active {
		lines = append(lines, m.ActiveTag)
	}
	if summary := gr59SniffSummary(rec); summary != "" {
		lines = append(lines, summary)
	}
	return strings.Join(lines, "\n")
}

// gr60HTTPHeadersCopy copies every captured header. The UI renders at most
// gr59InspectMaxHeaders rows, but a captured exchange can carry up to 512
// headers and an explicit copy must not silently truncate at the display cap.
func gr60HTTPHeadersCopy(list []capture.HTTPHeader) string {
	var b strings.Builder
	for _, h := range list {
		b.WriteString(h.Name)
		b.WriteString(": ")
		b.WriteString(h.Value)
		b.WriteString("\r\n")
	}
	return b.String()
}

// gr60RequestHeadersCopy keeps the captured order and duplicates, and adds the
// separately stored Host when the header list does not already carry it.
func gr60RequestHeadersCopy(ex *capture.HTTPExchange) string {
	hasHost := false
	for _, h := range ex.RequestHeaders {
		if strings.EqualFold(h.Name, "Host") {
			hasHost = true
			break
		}
	}
	var b strings.Builder
	if !hasHost && strings.TrimSpace(ex.Host) != "" {
		b.WriteString("Host: ")
		b.WriteString(ex.Host)
		b.WriteString("\r\n")
	}
	b.WriteString(gr60HTTPHeadersCopy(ex.RequestHeaders))
	return b.String()
}

// gr60BodyCopyText preserves valid UTF-8 text (including real newlines) and
// falls back to a Hex dump for binary bytes, matching what the UI shows.
func gr60BodyCopyText(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	// Valid UTF-8 with NUL bytes is still binary for copy purposes; send it to
	// Hex so the clipboard never carries raw control bytes as text.
	if utf8.Valid(data) && bytes.IndexByte(data, 0) < 0 {
		return string(data)
	}
	if out := capture.FormatHexDump(data); out != "" {
		return out
	}
	return gr59HexDump(data)
}

func gr60HTTPBodyCopyText(m *gr53CaptureMessages, data []byte, truncated bool) string {
	body := gr60BodyCopyText(data)
	if truncated {
		marker := fmt.Sprintf(m.InspectBodyTruncatedFmt, formatByteSize(capture.MaxHTTPBodyCaptureBytes))
		if body != "" {
			body += "\r\n"
		}
		body += marker
	}
	return body
}

// gr60FormatHTTPRequestCopy reconstructs the captured request as wire-like text
// with duplicate headers and their order preserved.
func gr60FormatHTTPRequestCopy(m *gr53CaptureMessages, ex *capture.HTTPExchange) string {
	if ex == nil {
		return ""
	}
	var b strings.Builder
	line := strings.TrimSpace(ex.Method + " " + firstNonEmpty(ex.Path, ex.URL) + " " + ex.Proto)
	b.WriteString(line)
	b.WriteString("\r\n")
	b.WriteString(gr60RequestHeadersCopy(ex))
	b.WriteString("\r\n")
	b.WriteString(gr60HTTPBodyCopyText(m, ex.RequestBody, ex.RequestTruncated))
	return b.String()
}

// gr60FormatHTTPResponseCopy reconstructs the captured response as wire-like
// text with duplicate headers and their order preserved.
func gr60FormatHTTPResponseCopy(m *gr53CaptureMessages, ex *capture.HTTPExchange) string {
	if ex == nil {
		return ""
	}
	var b strings.Builder
	parts := make([]string, 0, 3)
	if proto := strings.TrimSpace(ex.Proto); proto != "" {
		parts = append(parts, proto)
	}
	if ex.StatusCode != 0 {
		parts = append(parts, strconv.Itoa(ex.StatusCode))
	}
	if text := strings.TrimSpace(ex.StatusText); text != "" {
		parts = append(parts, text)
	}
	b.WriteString(strings.Join(parts, " "))
	b.WriteString("\r\n")
	b.WriteString(gr60HTTPHeadersCopy(ex.ResponseHeaders))
	b.WriteString("\r\n")
	b.WriteString(gr60HTTPBodyCopyText(m, ex.ResponseBody, ex.ResponseTruncated))
	return b.String()
}

// gr60PayloadCopyText returns the packet payload as text for the Copy Text
// action: UTF-8 bytes verbatim, otherwise a Hex dump so binary data is never
// mangled. The UI's truncation ellipsis is not part of the copied bytes.
func gr60PayloadCopyText(view capture.PacketView, pkt *capture.PacketRecord) string {
	return gr60BodyCopyText(gr59PacketPayload(view, pkt))
}
