package grpcclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"

	"gorequest/internal/core"
)

// Request supplies a first batch and optionally keeps a client stream open.
// Closing More half-closes the stream. A nil channel half-closes immediately
// after the initial batch. Progress receives immutable snapshots in order.
type Request struct {
	Path, JSON string
	More       <-chan string
	Progress   func(Result)
}

// Result retains messages already received on non-OK termination. Call's
// returned error carries the final status or a local validation failure.
type Result struct {
	Headers, Trailers metadata.MD
	Messages          []string
}

type inputBudget struct{ count, bytes, wire int }

func (b *inputBudget) decode(ctx context.Context, s *Schema, m Method, raw string) ([]*dynamicpb.Message, error) {
	if len(raw) > maxTotal-b.bytes {
		return nil, ErrLimit
	}
	b.bytes += len(raw)
	opts := protojson.UnmarshalOptions{Resolver: s.types, RecursionLimit: 64}
	// A single formatted JSON document may span lines. Otherwise require
	// exactly one complete document per nonempty line on client streams.
	lines := []string{raw}
	if m.ClientStreaming && !json.Valid([]byte(raw)) {
		lines = nil
		for line := range strings.SplitSeq(raw, "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			if len(lines)+b.count >= maxMessages {
				return nil, ErrLimit
			}
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return nil, ErrInput
	}
	var batch []*dynamicpb.Message
	for _, line := range lines {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b.count++
		if b.count > maxMessages || len(line) > maxMessage {
			return nil, ErrLimit
		}
		msg := dynamicpb.NewMessage(m.input)
		if err := opts.Unmarshal([]byte(line), msg); err != nil {
			return nil, ErrInput
		}
		size := proto.Size(msg)
		b.wire += size
		if size > maxMessage || b.wire > maxTotal {
			return nil, ErrLimit
		}
		batch = append(batch, msg)
	}
	return batch, nil
}

func (s *Schema) send(ctx context.Context, stream grpc.ClientStream, m Method, b inputBudget, batch []*dynamicpb.Message, more <-chan string) error {
	for {
		for _, msg := range batch {
			if err := stream.SendMsg(msg); err != nil {
				// Transport EOF is not the terminal status. RecvMsg owns that status.
				if err == io.EOF {
					return nil
				}
				return safeRPCError(err)
			}
		}
		if more == nil {
			return safeRPCError(stream.CloseSend())
		}
		select {
		case <-ctx.Done():
			return nil
		case raw, ok := <-more:
			if !ok {
				return safeRPCError(stream.CloseSend())
			}
			var err error
			batch, err = b.decode(ctx, s, m, raw)
			if err != nil {
				return err
			}
		}
	}
}

func displayMetadata(md metadata.MD, red *core.Redactor) metadata.MD {
	out := metadata.MD{}
	for key, values := range md {
		for _, value := range values {
			if strings.HasSuffix(key, "-bin") {
				value = base64.StdEncoding.EncodeToString([]byte(value))
			}
			if strings.Contains(key, "auth") || strings.Contains(key, "cookie") || strings.Contains(key, "token") || strings.Contains(key, "secret") || strings.Contains(key, "key") || strings.Contains(key, "password") {
				value = "***"
			}
			out.Append(key, red.RedactString(value))
		}
	}
	return out
}

// Call validates the initial batch before dialing and runs one RPC with
// independent send and receive loops. It joins the sender on every exit.
func (s *Schema) Call(parent context.Context, o Options, r Request) (Result, error) {
	ctx, cancel := o.context(parent)
	defer cancel()
	var result Result
	m, ok := s.Lookup(r.Path)
	if !ok || (!m.ClientStreaming && r.More != nil) {
		return result, ErrInput
	}
	var budget inputBudget
	batch, err := budget.decode(ctx, s, m, r.JSON)
	if err != nil {
		return result, err
	}
	cc, callCtx, red, err := o.connect(ctx)
	if err != nil {
		return result, err
	}
	defer cc.Close()
	desc := grpc.StreamDesc{ClientStreams: m.ClientStreaming, ServerStreams: m.ServerStreaming}
	stream, err := cc.NewStream(callCtx, &desc, m.Path)
	if err != nil {
		return result, safeRPCError(err)
	}
	sent := make(chan error, 1)
	go func() {
		err := s.send(ctx, stream, m, budget, batch, r.More)
		if err != nil {
			cancel()
		}
		sent <- err
	}()
	err = s.receive(stream, m, red, r.Progress, &result)
	cancel()
	sendErr := <-sent
	if sendErr != nil && sendErr != context.Canceled && (err == nil || status.Code(err) == codes.Canceled) {
		err = sendErr
	}
	return result, err
}

func (s *Schema) receive(stream grpc.ClientStream, m Method, red *core.Redactor, progress func(Result), result *Result) error {
	hdr, err := stream.Header()
	if err != nil {
		return safeRPCError(err)
	}
	result.Headers = displayMetadata(hdr, red)
	if progress != nil && len(hdr) > 0 {
		progress(*result)
	}
	opts := protojson.MarshalOptions{Resolver: s.types}
	total, wire := 0, 0
	for {
		msg := dynamicpb.NewMessage(m.output)
		err := stream.RecvMsg(msg)
		if err != nil {
			result.Trailers = displayMetadata(stream.Trailer(), red)
			if err == io.EOF && m.ServerStreaming {
				return nil
			}
			return safeRPCError(err)
		}
		wire += proto.Size(msg)
		if len(result.Messages) >= maxMessages || wire > maxTotal {
			return ErrLimit
		}
		data, err := opts.Marshal(msg)
		if err != nil {
			return ErrSchema
		}
		text := red.RedactString(string(data))
		total += len(text)
		if total > maxTotal {
			return ErrLimit
		}
		result.Messages = append(result.Messages, text)
		if !m.ServerStreaming {
			// grpc-go checks EOF and the final status inside this single RecvMsg.
			result.Trailers = displayMetadata(stream.Trailer(), red)
			return nil
		}
		if progress != nil {
			snapshot := *result
			snapshot.Messages = result.Messages[:len(result.Messages):len(result.Messages)]
			progress(snapshot)
		}
	}
}
