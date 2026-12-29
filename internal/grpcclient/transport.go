package grpcclient

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"gorequest/internal/core"
)

const (
	maxMetadata = 16 << 10
	maxMessage  = 1 << 20
	maxTotal    = 4 << 20
	maxMessages = 100
)

// Options is a snapshot for a single reflection or call. Metadata consists of
// key:value lines, with standard base64 for -bin values.
type Options struct {
	Target, Env, Metadata string
	Plaintext, Confirmed  bool
	Policy                core.MergedTargetPolicy
	Timeout               time.Duration
}

var (
	dnsLabel    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	metadataKey = regexp.MustCompile(`^[a-z0-9_.-]+$`)
)

func (o Options) endpoint() (string, error) {
	if len(o.Target) > 260 {
		return "", ErrTarget
	}
	host, port, err := net.SplitHostPort(o.Target)
	n, parseErr := strconv.ParseUint(port, 10, 16)
	if err != nil || parseErr != nil || n == 0 || host == "" || len(host) > 253 {
		return "", ErrTarget
	}
	host = strings.ToLower(host)
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" || ip.Is4In6() {
			return "", ErrTarget
		}
		host = ip.String()
	} else {
		for label := range strings.SplitSeq(host, ".") {
			if !dnsLabel.MatchString(label) {
				return "", ErrTarget
			}
		}
	}
	scheme := "https"
	if o.Plaintext {
		if !core.IsLoopbackHost(host) {
			return "", ErrTarget
		}
		scheme = "http"
	}
	// Adapt the authority to core's origin policy only. Treat even discovery
	// conservatively as a potentially mutating operation.
	check := func(addr string) error {
		dec, err := core.EvaluateTarget(o.Policy, core.TargetCheckInput{
			URL: scheme + "://" + addr, Method: "POST", EnvID: o.Env, HasCredentials: o.Metadata != "",
			Interactive: true, Confirmed: o.Confirmed,
		})
		if err != nil || dec == nil {
			return ErrPolicy
		}
		if dec.Outcome == core.DecisionConfirmRequired {
			return ErrConfirm
		}
		if dec.Outcome != core.DecisionAllow {
			return ErrPolicy
		}
		return nil
	}
	addr := net.JoinHostPort(host, port)
	if err := check(addr); err != nil {
		return "", err
	}
	if o.Plaintext && host == "localhost" {
		// No resolver or proxy may redirect a plaintext connection off loopback.
		addr = net.JoinHostPort("127.0.0.1", port)
		if err := check(addr); err != nil {
			return "", err
		}
	}
	return addr, nil
}

func parseMetadata(raw string) (metadata.MD, *core.Redactor, error) {
	if len(raw) > maxMetadata {
		return nil, nil, ErrLimit
	}
	md := metadata.MD{}
	red := core.NewRedactor()
	count := 0
	for line := range strings.SplitSeq(raw, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		count++
		if count > 64 {
			return nil, nil, ErrLimit
		}
		k, v, ok := strings.Cut(line, ":")
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		if !ok || !metadataKey.MatchString(k) || strings.HasPrefix(k, "grpc-") ||
			k == "content-type" || k == "te" || k == "host" || k == "user-agent" {
			return nil, nil, ErrMetadata
		}
		if strings.HasSuffix(k, "-bin") {
			b, err := base64.StdEncoding.DecodeString(v)
			if err != nil {
				return nil, nil, ErrMetadata
			}
			v = string(b)
		} else {
			for _, r := range v {
				if r < 32 || r > 126 {
					return nil, nil, ErrMetadata
				}
			}
			if strings.EqualFold(k, "authorization") {
				if _, token, ok := strings.Cut(v, " "); ok {
					red.RegisterSecret(strings.TrimSpace(token))
				}
			}
		}
		red.RegisterSecret(v)
		md.Append(k, v)
	}
	return md, red, nil
}

func (o Options) context(parent context.Context) (context.Context, context.CancelFunc) {
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return context.WithTimeout(parent, min(timeout, 2*time.Minute))
}

func (o Options) connect(ctx context.Context) (*grpc.ClientConn, context.Context, *core.Redactor, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	addr, err := o.endpoint()
	if err != nil {
		return nil, nil, nil, err
	}
	md, red, err := parseMetadata(o.Metadata)
	if err != nil {
		return nil, nil, nil, err
	}
	creds := credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})
	if o.Plaintext {
		creds = insecure.NewCredentials()
	}
	cc, err := grpc.NewClient("passthrough:///"+addr,
		grpc.WithTransportCredentials(creds), grpc.WithNoProxy(), grpc.WithDisableRetry(),
		grpc.WithMaxHeaderListSize(maxMetadata),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxMessage), grpc.MaxCallSendMsgSize(maxMessage)))
	if err != nil {
		return nil, nil, nil, ErrTarget
	}
	return cc, metadata.NewOutgoingContext(ctx, md), red, nil
}

// Preserve the protocol code, never peer-controlled descriptions or details.
func safeRPCError(err error) error {
	if err == nil {
		return nil
	}
	if err == context.DeadlineExceeded || err == context.Canceled {
		return err
	}
	code := status.Code(err)
	if code == codes.OK || code > codes.Unauthenticated {
		code = codes.Unknown
	}
	return status.Error(code, code.String())
}
