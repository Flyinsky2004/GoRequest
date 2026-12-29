package desktop

import (
	"context"
	"errors"
	"strconv"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"gorequest/internal/core"
	"gorequest/internal/grpcclient"
)

type gr65GrpcAction int

const (
	gr65GrpcLoad gr65GrpcAction = iota
	gr65GrpcReflect
	gr65GrpcCall
)

type gr65GrpcInput struct {
	target, proto, method, metadata, body, deadline string
	plain, manual                                   bool
}

type gr65GrpcState struct {
	gr65GrpcInput
	schema                *grpcclient.Schema
	remote                bool
	paths                 []string
	running               context.Context
	cancel                context.CancelFunc
	more                  chan string
	action                gr65GrpcAction
	confirm               *gr65GrpcInput
	confirmEnv            string
	err                   error
	completed, showResult bool
	result                grpcclient.Result
	index                 int
}

func (a *App) gr65GrpcOpen() {
	if a.closed || a.ps == nil || a.ps.project == nil || a.gr65Grpc != nil {
		return
	}
	a.gr65Grpc = &gr65GrpcState{gr65GrpcInput: gr65GrpcInput{deadline: "15", body: "{}"}}
}

func (a *App) gr65GrpcClose() {
	if st := a.gr65Grpc; st != nil && st.cancel != nil {
		st.cancel()
	}
	a.gr65Grpc = nil
}

func (st *gr65GrpcState) gr65GrpcInvalidate(schema bool) {
	st.err = nil
	st.confirm = nil
	st.completed = false
	st.showResult = false
	st.result = grpcclient.Result{}
	st.index = 0
	if schema {
		st.schema = nil
		st.paths = nil
		st.method = ""
		st.remote = false
	}
}

type gr65GrpcEvent struct {
	schema *grpcclient.Schema
	result grpcclient.Result
	err    error
	done   bool
}

// Only frozen values and a window dispatcher cross into the worker.
func gr65GrpcRun(ctx context.Context, action gr65GrpcAction, root string, opts grpcclient.Options,
	path, body string, schema *grpcclient.Schema, more <-chan string, post func(gr65GrpcEvent)) {
	ev := gr65GrpcEvent{done: true}
	switch action {
	case gr65GrpcLoad:
		ev.schema, ev.err = grpcclient.Load(ctx, root, path)
	case gr65GrpcReflect:
		ev.schema, ev.err = grpcclient.Reflect(ctx, opts)
	case gr65GrpcCall:
		ev.result, ev.err = schema.Call(ctx, opts, grpcclient.Request{Path: path, JSON: body, More: more, Progress: func(r grpcclient.Result) {
			post(gr65GrpcEvent{result: r})
		}})
	}
	post(ev)
}

var gr65GrpcDeadline = errors.New("invalid deadline")
var gr65GrpcPending = errors.New("previous batch pending")

func (a *App) gr65GrpcStart(action gr65GrpcAction, approve bool) {
	st := a.gr65Grpc
	if st == nil || st.running != nil || a.closed || a.win == nil || a.win.IsDestroyed() || a.ps == nil || a.ps.project == nil {
		return
	}
	env := a.ps.currentEnv()
	confirmed := approve && st.confirm != nil && st.action == action && *st.confirm == st.gr65GrpcInput && env == st.confirmEnv
	st.gr65GrpcInvalidate(action != gr65GrpcCall)
	st.action = action
	in := st.gr65GrpcInput
	path := in.proto
	var opts grpcclient.Options
	if action != gr65GrpcLoad {
		sec, err := strconv.Atoi(in.deadline)
		if err != nil || sec < 1 || sec > 120 {
			st.err = gr65GrpcDeadline
			return
		}
		dev := projectNetStateFor(a.ps, a).netStore.DeviceSettings()
		opts = grpcclient.Options{Target: in.target, Env: env, Plaintext: in.plain, Timeout: time.Duration(sec) * time.Second,
			Policy: core.MergeTargetPolicy(&dev.DevicePolicy, nil), Confirmed: confirmed, Metadata: in.metadata}
	}
	if action == gr65GrpcCall {
		if st.schema == nil {
			st.err = grpcclient.ErrSchema
			return
		}
		method, ok := st.schema.Lookup(in.method)
		if !ok {
			st.err = grpcclient.ErrInput
			return
		}
		path = in.method
		if method.ClientStreaming && in.manual {
			st.more = make(chan string, 1)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	st.running, st.cancel = ctx, cancel
	win := a.win
	post := func(ev gr65GrpcEvent) {
		if win.IsDestroyed() {
			return
		}
		win.Update(func() {
			current := a.gr65Grpc
			// The context identity is unique across close, reopen and retry.
			if a.closed || win.IsDestroyed() || current == nil || current.running != ctx {
				return
			}
			current.result = ev.result
			if !ev.done {
				return
			}
			cancel()
			current.running, current.cancel, current.more = nil, nil, nil
			current.err = ev.err
			if errors.Is(ev.err, grpcclient.ErrConfirm) {
				current.confirm, current.confirmEnv = &in, env
			}
			if ev.schema != nil {
				current.schema = ev.schema
				current.paths = ev.schema.Paths()
				current.method = current.paths[0]
				current.remote = action == gr65GrpcReflect
			}
			_, rpcStatus := status.FromError(ev.err)
			current.completed = action == gr65GrpcCall && (rpcStatus || len(ev.result.Messages) > 0 || len(ev.result.Trailers) > 0)
			if current.completed {
				current.showResult = true
			}
		})
	}
	go gr65GrpcRun(ctx, action, a.ps.project.Dir, opts, path, in.body, st.schema, st.more, post)
}

func (a *App) gr65GrpcText(zh, en string) string {
	if a.msg() == englishMessages {
		return en
	}
	return zh
}

func (a *App) gr65GrpcStatus(st *gr65GrpcState) string {
	tr := a.gr65GrpcText
	switch st.err {
	case nil:
		if st.running != nil {
			return tr("进行中…", "In progress…")
		}
		if st.completed {
			return "gRPC · OK"
		}
		if st.schema != nil {
			return strconv.Itoa(len(st.paths)) + tr(" 个方法", " methods")
		}
		return tr("加载 Proto 或主动查询服务", "Load a proto or request reflection")
	case gr65GrpcPending:
		return tr("上一批仍在排队，请稍后再发送", "Previous batch still queued. Retry shortly.")
	case gr65GrpcDeadline:
		return tr("时限须在 1 到 120 秒之间", "Use a deadline of 1–120 seconds")
	case grpcclient.ErrPath:
		return tr("请检查项目内的 Proto 路径和导入，禁止符号链接", "Check project proto paths and imports. No symlinks.")
	case grpcclient.ErrSchema:
		return tr("服务定义无效、缺少依赖或没有可用方法", "Invalid schema, missing imports or no methods")
	case grpcclient.ErrTarget:
		return tr("请填写主机和端口，明文仅限回环", "Use host:port. Plaintext requires loopback.")
	case grpcclient.ErrPolicy:
		return tr("目标策略已拒绝连接", "Target policy denied this connection")
	case grpcclient.ErrConfirm:
		return tr("生产目标，需确认本次操作", "Production target. Confirm this operation.")
	case grpcclient.ErrInput:
		return tr("检查 JSON、字段类型和消息数量", "Check JSON, field types and message count")
	case grpcclient.ErrMetadata:
		return tr("检查元数据键、值和 Base64 编码", "Check metadata keys, values and base64")
	case grpcclient.ErrLimit:
		return tr("文件、消息或元数据超过限制", "File, message or metadata limit exceeded")
	case context.Canceled:
		return "gRPC · Canceled"
	case context.DeadlineExceeded:
		return "gRPC · DeadlineExceeded"
	}
	code := status.Code(st.err)
	if code == codes.Unavailable {
		return tr("Unavailable · 检查连接与 TLS 证书", "Unavailable · Check connection and TLS certificate")
	}
	return "gRPC · " + code.String()
}
