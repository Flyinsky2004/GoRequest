package desktop

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/emptypb"

	"gorequest/internal/grpcclient"
)

func gr65GrpcProject(t *testing.T) (*App, *queuedTestWindow) {
	t.Helper()
	mgr, _ := newTestManager(t)
	mgr.newWindow = func(s windowSpec) window { return newQueuedTestWindow(s.Title) }
	if err := mgr.openProject(writeProject(t, "DebugProject")); err != nil {
		t.Fatal(err)
	}
	a := mgr.workspaces[0]
	w := a.win.(*queuedTestWindow)
	t.Cleanup(w.Close)
	const source = `syntax="proto3"; message Item {} service Sample { rpc Echo(Item) returns (Item); }`
	if err := os.WriteFile(filepath.Join(a.ps.project.Dir, "demo.proto"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	return a, w
}

func gr65GrpcWait(t *testing.T, w *queuedTestWindow, until func() bool) {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for !until() {
		select {
		case <-w.notifyCh:
			w.drainUI()
		case <-timer.C:
			t.Fatal("window callback did not finish")
		}
	}
}

func gr65GrpcClick(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
}

func TestGR65GrpcProjectMenu(t *testing.T) {
	for _, tc := range []struct {
		lang             language
		menu, path, load string
	}{
		{langEnglish, "gRPC Debugger…", "Proto path", "Load proto"},
		{langSimplifiedChinese, "gRPC 调试器…", "Proto 路径", "加载 Proto"},
	} {
		t.Run(string(tc.lang), func(t *testing.T) {
			a, w := gr65GrpcProject(t)
			a.mgr.cfg.cfg.Language = string(tc.lang)
			tt := ui.NewTester(a.View, 1200, 1100)
			tt.Frame()
			gr65GrpcClick(t, tt, a.ps.name())
			gr65GrpcClick(t, tt, tc.menu)
			if a.gr65Grpc == nil || !a.gr62nModalBlocksSend() || a.gr65Grpc.plain || a.gr65Grpc.running != nil {
				t.Fatal("opening must be idle with TLS")
			}
			gr65GrpcClick(t, tt, tc.path)
			tt.Type("demo.proto")
			tt.Frame()
			gr65GrpcClick(t, tt, tc.load)
			gr65GrpcWait(t, w, func() bool { return a.gr65Grpc.running == nil })
			tt.Frame()
			if !tt.HasText("/Sample/Echo") || a.gr65Grpc.method != "/Sample/Echo" || len(a.ps.tabs) != 0 {
				t.Fatalf("load did not reach the method selector: %v", a.gr65Grpc.err)
			}
			tt.SetSize(540, 420)
			tt.Frame()
			gr65GrpcClick(t, tt, a.gr65GrpcText("关闭 gRPC 调试器", "Close gRPC debugger"))
			if a.gr65Grpc != nil {
				t.Fatal("close retained debugger")
			}
		})
	}
}

func TestGR65GrpcRejectQueuedResultAfterReopen(t *testing.T) {
	a, w := gr65GrpcProject(t)
	a.gr65GrpcOpen()
	a.gr65Grpc.proto = "demo.proto"
	a.gr65GrpcStart(gr65GrpcLoad, false)
	ctx := a.gr65Grpc.running
	if ctx == nil {
		t.Fatal("load was not scheduled")
	}
	a.gr65GrpcStart(gr65GrpcReflect, false)
	if a.gr65Grpc.running != ctx {
		t.Fatal("duplicate operation replaced load")
	}
	select {
	case <-w.notifyCh:
	case <-time.After(5 * time.Second):
		t.Fatal("no result queued")
	}
	a.gr65GrpcClose()
	a.gr65GrpcOpen()
	w.drainUI()
	if ctx.Err() == nil || a.gr65Grpc.schema != nil || a.gr65Grpc.err != nil {
		t.Fatal("late result escaped the original dialog")
	}
}

func TestGR65GrpcConfirmAndCloseReflection(t *testing.T) {
	a, w := gr65GrpcProject(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	entered, ended := make(chan struct{}), make(chan struct{})
	srv := grpc.NewServer(grpc.UnknownServiceHandler(func(_ any, ss grpc.ServerStream) error {
		close(entered)
		<-ss.Context().Done()
		close(ended)
		return ss.Context().Err()
	}))
	t.Cleanup(srv.Stop)
	go srv.Serve(ln)
	a.ps.envSel = "prod"
	a.gr65GrpcOpen()
	st := a.gr65Grpc
	st.proto = "demo.proto"
	a.gr65GrpcStart(gr65GrpcLoad, false)
	gr65GrpcWait(t, w, func() bool { return st.running == nil })
	if st.method != "/Sample/Echo" {
		t.Fatalf("fixture load: %v", st.err)
	}
	tt := ui.NewTester(a.View, 1200, 900)
	tt.Frame()
	gr65GrpcClick(t, tt, "Target")
	tt.Type(ln.Addr().String())
	tt.Frame()
	gr65GrpcClick(t, tt, "Plaintext (loopback only)")
	gr65GrpcClick(t, tt, "Reflect")
	gr65GrpcWait(t, w, func() bool { return st.running == nil })
	if st.err != grpcclient.ErrConfirm || st.schema != nil {
		t.Fatalf("confirmation required before discovery: %v", st.err)
	}
	select {
	case <-entered:
		t.Fatal("premature connection")
	default:
	}
	tt.Frame()
	gr65GrpcClick(t, tt, "Confirm once")
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("confirmed reflection did not start")
	}
	w.Close()
	if a.gr65Grpc != nil || !a.closed {
		t.Fatal("window teardown retained dialog")
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("reflection survived window close")
	}
}

func TestGR65GrpcCallFromDialog(t *testing.T) {
	a, w := gr65GrpcProject(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer(grpc.UnknownServiceHandler(func(_ any, ss grpc.ServerStream) error {
		if err := ss.RecvMsg(&emptypb.Empty{}); err != nil {
			return err
		}
		ss.SetTrailer(metadata.Pairs("x-end", "done"))
		return ss.SendMsg(&emptypb.Empty{})
	}))
	t.Cleanup(srv.Stop)
	go srv.Serve(ln)
	tt := ui.NewTester(a.View, 1200, 1100)
	tt.SetDark(true)
	tt.Frame()
	gr65GrpcClick(t, tt, a.ps.name())
	gr65GrpcClick(t, tt, "gRPC Debugger…")
	gr65GrpcClick(t, tt, "Target")
	tt.Type(ln.Addr().String())
	tt.Frame()
	gr65GrpcClick(t, tt, "Plaintext (loopback only)")
	gr65GrpcClick(t, tt, "Proto path")
	tt.Type("demo.proto")
	tt.Frame()
	gr65GrpcClick(t, tt, "Load proto")
	gr65GrpcWait(t, w, func() bool { return a.gr65Grpc.running == nil })
	tt.Frame()
	gr65GrpcClick(t, tt, "Call")
	gr65GrpcWait(t, w, func() bool { return a.gr65Grpc.running == nil })
	tt.Frame()
	st := a.gr65Grpc
	if !tt.HasText("gRPC · OK") || !st.showResult || len(st.result.Messages) != 1 || st.result.Messages[0] != "{}" || len(st.result.Trailers.Get("x-end")) != 1 {
		t.Fatalf("RPC did not reach response: %v", st.err)
	}
	if len(a.ps.tabs) != 0 || len(a.historyRecords) != 0 || a.ps.hasDirty() {
		t.Fatal("debugger changed HTTP workspace")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.gr65Grpc != nil {
		t.Fatal("Escape retained dialog")
	}
}
