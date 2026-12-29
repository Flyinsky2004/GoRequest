package grpcclient

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	ref "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"

	"gorequest/internal/core"
)

const fixtureProto = `syntax="proto3";
package fixture;
import "shared.proto";
message Item { int64 id=1; Shared extra=2; }
service Echo {
 rpc One(Item) returns (Item);
 rpc Watch(Item) returns (stream Item);
 rpc Collect(stream Item) returns (Item);
 rpc Chat(stream Item) returns (stream Item);
}`

func writeProto(t *testing.T, root, name, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func fixtureSchema(t *testing.T) *Schema {
	t.Helper()
	dir := t.TempDir()
	writeProto(t, dir, "shared.proto", `syntax="proto3"; package fixture; message Shared {bytes data=1;}`)
	writeProto(t, dir, "api.proto", fixtureProto)
	s, err := Load(t.Context(), dir, "api.proto")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Use real HTTP/2 streams and a private reflection registry. No application
// stubs or registrations in the global protobuf registry are needed.
func serveFixture(t *testing.T, s *Schema, reflectService bool) Options {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	t.Cleanup(server.Stop)
	m, _ := s.Lookup("/fixture.Echo/One")
	newItem := func() *dynamicpb.Message { return dynamicpb.NewMessage(m.input) }
	headers := metadata.Pairs("x-initial", "first", "set-cookie", "hidden")
	trailers := metadata.Pairs("x-final", "last", "proof-bin", "\x00\xff")
	svc := grpc.ServiceDesc{ServiceName: "fixture.Echo", HandlerType: (*any)(nil)}
	svc.Methods = []grpc.MethodDesc{{MethodName: "One", Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
		msg := newItem()
		if err := dec(msg); err != nil {
			return nil, err
		}
		md, _ := metadata.FromIncomingContext(ctx)
		if !slices.Equal(md.Get("test-bin"), []string{"\x01\x02"}) {
			return nil, status.Error(codes.InvalidArgument, "missing binary metadata")
		}
		if err := grpc.SetHeader(ctx, headers); err != nil {
			return nil, err
		}
		if err := grpc.SetTrailer(ctx, trailers); err != nil {
			return nil, err
		}
		return msg, nil
	}}}
	for _, name := range []string{"Watch", "Collect", "Chat"} {
		method, _ := s.Lookup("/fixture.Echo/" + name)
		svc.Streams = append(svc.Streams, grpc.StreamDesc{StreamName: name, ClientStreams: method.ClientStreaming, ServerStreams: method.ServerStreaming,
			Handler: func(_ any, stream grpc.ServerStream) error {
				if err := stream.SendHeader(headers); err != nil {
					return err
				}
				stream.SetTrailer(trailers)
				var last *dynamicpb.Message
				for {
					msg := newItem()
					err := stream.RecvMsg(msg)
					if err == io.EOF {
						if name == "Collect" && last != nil {
							return stream.SendMsg(last)
						}
						return nil
					}
					if err != nil {
						return err
					}
					last = msg
					if name == "Collect" {
						continue
					}
					if err := stream.SendMsg(msg); err != nil {
						return err
					}
					if name == "Watch" {
						id := msg.Get(m.input.Fields().ByName("id")).Int()
						switch id {
						case 7:
							return status.Error(codes.Aborted, "untrusted peer details")
						case 8:
							<-stream.Context().Done()
							return stream.Context().Err()
						case 9:
							for range maxMessages {
								if err := stream.SendMsg(msg); err != nil {
									return err
								}
							}
							return nil
						}
						return stream.SendMsg(msg)
					}
				}
			}})
	}
	server.RegisterService(&svc, nil)
	if reflectService {
		files := new(protoregistry.Files)
		if err := files.RegisterFile(m.input.ParentFile()); err != nil {
			t.Fatal(err)
		}
		ref.RegisterServerReflectionServer(server, reflection.NewServerV1(reflection.ServerOptions{Services: server, DescriptorResolver: files}))
	}
	go func() {
		if err := server.Serve(ln); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Errorf("serve: %v", err)
		}
	}()
	return Options{Target: ln.Addr().String(), Plaintext: true, Metadata: "test-bin: AQI=\nauthorization: Bearer test-only-value", Timeout: 5 * time.Second, Policy: core.MergeTargetPolicy(nil, nil)}
}

func TestFourModes(t *testing.T) {
	local := fixtureSchema(t)
	for _, discover := range []bool{false, true} {
		o := serveFixture(t, local, discover)
		s := local
		if discover {
			var err error
			s, err = Reflect(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
		} else if _, err := Reflect(t.Context(), o); status.Code(err) != codes.Unimplemented {
			t.Fatalf("reflection unexpectedly available: %v", err)
		}
		if !slices.Equal(local.Paths(), s.Paths()) || len(s.Paths()) != 4 {
			t.Fatal(s.Paths())
		}
		const first = `{"id":"9007199254740993"}`
		const second = `{"id":"2"}`
		for _, tc := range []struct {
			name, body string
			want       []string
		}{
			{"One", first, []string{first}},
			{"Watch", first, []string{first, first}},
			{"Collect", first + "\n" + second, []string{second}},
			{"Chat", first + "\n" + second, []string{first, second}},
		} {
			t.Run(fmt.Sprintf("%s/reflection=%t", tc.name, discover), func(t *testing.T) {
				r, err := s.Call(t.Context(), o, Request{Path: "/fixture.Echo/" + tc.name, JSON: tc.body})
				if err != nil || !slices.Equal(r.Messages, tc.want) {
					t.Fatalf("messages %v, error %v", r.Messages, err)
				}
				if !slices.Equal(r.Headers.Get("x-initial"), []string{"first"}) || !slices.Equal(r.Headers.Get("set-cookie"), []string{"***"}) ||
					!slices.Equal(r.Trailers.Get("x-final"), []string{"last"}) || !slices.Equal(r.Trailers.Get("proof-bin"), []string{"AP8="}) {
					t.Fatalf("metadata %v %v", r.Headers, r.Trailers)
				}
			})
		}
	}
}

func TestBidiInterleaveAndHalfClose(t *testing.T) {
	s := fixtureSchema(t)
	o := serveFixture(t, s, true)
	more := make(chan string, 1)
	r, err := s.Call(t.Context(), o, Request{Path: "/fixture.Echo/Chat", JSON: `{"id":"1"}`, More: more, Progress: func(r Result) {
		if len(r.Messages) == 1 {
			more <- `{"id":"2"}`
			close(more)
		}
	}})
	if err != nil || !slices.Equal(r.Messages, []string{`{"id":"1"}`, `{"id":"2"}`}) {
		t.Fatalf("interleave %v %v", r.Messages, err)
	}
}

func TestPartialStreamAndBounds(t *testing.T) {
	s := fixtureSchema(t)
	o := serveFixture(t, s, true)
	watch := Request{Path: "/fixture.Echo/Watch", JSON: `{"id":"7"}`}
	r, err := s.Call(t.Context(), o, watch)
	if status.Code(err) != codes.Aborted || strings.Contains(err.Error(), "untrusted") || len(r.Messages) != 1 || len(r.Trailers.Get("x-final")) != 1 {
		t.Fatalf("error stream: %v %v", r, err)
	}
	watch.JSON = `{"id":"9"}`
	r, err = s.Call(t.Context(), o, watch)
	if !errors.Is(err, ErrLimit) || len(r.Messages) != maxMessages {
		t.Fatalf("limit: %d %v", len(r.Messages), err)
	}
	watch.JSON = `{"id":"8"}`
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	watch.Progress = func(r Result) {
		if len(r.Messages) > 0 {
			cancel()
		}
	}
	r, err = s.Call(ctx, o, watch)
	if status.Code(err) != codes.Canceled || len(r.Messages) != 1 {
		t.Fatalf("cancel: %v %v", r, err)
	}
	watch.Progress = nil
	o.Timeout = 500 * time.Millisecond
	_, err = s.Call(t.Context(), o, watch)
	if status.Code(err) != codes.DeadlineExceeded && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline: %v", err)
	}
}

func TestProjectBoundary(t *testing.T) {
	dir := t.TempDir()
	writeProto(t, dir, "bad.proto", fixtureProto)
	writeProto(t, dir, "large.proto", strings.Repeat(" ", maxFile+1))
	if _, err := Load(t.Context(), dir, "large.proto"); err != ErrLimit {
		t.Fatalf("large file: %v", err)
	}
	outside := t.TempDir()
	writeProto(t, outside, "shared.proto", `syntax="proto3"; package fixture; message Shared {}`)
	if err := os.Symlink(filepath.Join(outside, "shared.proto"), filepath.Join(dir, "shared.proto")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"bad.proto", "shared.proto", "link/shared.proto", "../shared.proto", "/outside.proto", `..\shared.proto`, "C:/test.proto", "large.txt"} {
		if _, err := Load(t.Context(), dir, path); err != ErrPath {
			t.Errorf("path %q: %v", path, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "bad.proto")); err != nil || string(b) != fixtureProto {
		t.Fatal("source changed")
	}
}

func TestNoDialBeforeValidation(t *testing.T) {
	s := fixtureSchema(t)
	// An invalid target distinguishes request validation from a dial attempt.
	for _, tc := range []struct {
		method, body string
		want         error
	}{
		{"One", "{}\n{}", ErrInput}, {"Chat", "{}\n{\"bad\":true}", ErrInput},
		{"Chat", strings.Repeat("{}\n", maxMessages+1), ErrLimit}, {"One", strings.Repeat(" ", maxMessage+1), ErrLimit},
	} {
		if _, err := s.Call(t.Context(), Options{}, Request{Path: "/fixture.Echo/" + tc.method, JSON: tc.body}); err != tc.want {
			t.Fatalf("%s: %v", tc.method, err)
		}
	}
	for _, addr := range []string{"example.test:1234", "[fe80::1%bad]:80", "[::ffff:127.0.0.1]:80", "user@localhost:80", "localhost:0", "dns:///localhost:80"} {
		if _, err := (Options{Target: addr, Plaintext: true}).endpoint(); err != ErrTarget {
			t.Errorf("target %q: %v", addr, err)
		}
	}
	o := Options{Target: "localhost:50051", Plaintext: true, Policy: core.MergeTargetPolicy(&core.DeviceTargetPolicy{DeniedHosts: []string{"127.0.0.1"}}, nil)}
	if _, err := Reflect(t.Context(), o); err != ErrPolicy {
		t.Fatalf("reflection policy: %v", err)
	}
	if _, err := s.Call(t.Context(), o, Request{Path: "/fixture.Echo/One", JSON: "{}"}); err != ErrPolicy {
		t.Fatalf("call policy: %v", err)
	}
	o.Policy = core.MergeTargetPolicy(nil, nil)
	o.Env = "prod"
	if _, err := o.endpoint(); err != ErrConfirm {
		t.Fatalf("production: %v", err)
	}
	o.Confirmed = true
	if addr, err := o.endpoint(); err != nil || addr != "127.0.0.1:50051" {
		t.Fatalf("confirmed: %s %v", addr, err)
	}
	for _, value := range []string{"grpc-timeout: 9S", "secret-bin: !", "x: value\rhidden", "missing"} {
		if _, _, err := parseMetadata(value); err != ErrMetadata {
			t.Errorf("metadata accepted: %v", err)
		}
	}
}

func TestTLSDefaultAndCanceledReflection(t *testing.T) {
	s := fixtureSchema(t)
	o := serveFixture(t, s, true)
	o.Plaintext = false
	if _, err := Reflect(t.Context(), o); status.Code(err) != codes.Unavailable {
		t.Fatalf("TLS to plaintext: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Reflect(ctx, o); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled: %v", err)
	}
}

func TestUntrustedLocalCertificate(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
	})))
	t.Cleanup(srv.Stop)
	go srv.Serve(ln)
	o := Options{Target: ln.Addr().String(), Timeout: 5 * time.Second}
	if _, err := Reflect(t.Context(), o); status.Code(err) != codes.Unavailable {
		t.Fatalf("untrusted reflection: %v", err)
	}
	s := fixtureSchema(t)
	if _, err := s.Call(t.Context(), o, Request{Path: "/fixture.Echo/One", JSON: "{}"}); status.Code(err) != codes.Unavailable {
		t.Fatalf("untrusted call: %v", err)
	}
}
