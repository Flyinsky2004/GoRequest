package grpcclient

import (
	"context"
	"io"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	ref "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

// Reflect discovers the advertised application services over a single stream.
// v1alpha uses the same wire fields and is attempted only on Unimplemented.
func Reflect(parent context.Context, o Options) (*Schema, error) {
	ctx, cancel := o.context(parent)
	defer cancel()
	cc, ctx, _, err := o.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer cc.Close()
	s, err := discover(ctx, cc, ref.ServerReflection_ServerReflectionInfo_FullMethodName)
	if status.Code(err) == codes.Unimplemented && ctx.Err() == nil {
		return discover(ctx, cc, "/grpc.reflection.v1alpha.ServerReflection/ServerReflectionInfo")
	}
	return s, err
}

func discover(ctx context.Context, cc *grpc.ClientConn, path string) (*Schema, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := cc.NewStream(ctx, &ref.ServerReflection_ServiceDesc.Streams[0], path)
	if err != nil {
		return nil, safeRPCError(err)
	}
	defer stream.CloseSend()
	total := 0
	query := func(req *ref.ServerReflectionRequest) (*ref.ServerReflectionResponse, error) {
		if err := stream.SendMsg(req); err != nil && err != io.EOF {
			return nil, safeRPCError(err)
		}
		resp := new(ref.ServerReflectionResponse)
		if err := stream.RecvMsg(resp); err != nil {
			if err == io.EOF {
				return nil, ErrSchema
			}
			return nil, safeRPCError(err)
		}
		total += proto.Size(resp)
		if total > maxSchema {
			return nil, ErrLimit
		}
		if e := resp.GetErrorResponse(); e != nil {
			if e.ErrorCode <= 0 || e.ErrorCode > int32(codes.Unauthenticated) {
				return nil, ErrSchema
			}
			code := codes.Code(e.ErrorCode)
			return nil, status.Error(code, code.String())
		}
		return resp, nil
	}
	list, err := query(&ref.ServerReflectionRequest{MessageRequest: &ref.ServerReflectionRequest_ListServices{}})
	if err != nil {
		return nil, err
	}
	services := list.GetListServicesResponse().GetService()
	if len(services) > maxMethods {
		return nil, ErrLimit
	}
	advertised := map[string]bool{}
	files := map[string]*descriptorpb.FileDescriptorProto{}
	set := new(descriptorpb.FileDescriptorSet)
	fetch := func(req *ref.ServerReflectionRequest) error {
		resp, err := query(req)
		if err != nil {
			return err
		}
		data := resp.GetFileDescriptorResponse()
		if data == nil {
			return ErrSchema
		}
		for _, raw := range data.FileDescriptorProto {
			if len(raw) > maxFile {
				return ErrLimit
			}
			f := new(descriptorpb.FileDescriptorProto)
			if (proto.UnmarshalOptions{RecursionLimit: 64}).Unmarshal(raw, f) != nil || f.GetName() == "" {
				return ErrSchema
			}
			if old := files[f.GetName()]; old != nil {
				if !proto.Equal(old, f) {
					return ErrSchema
				}
				continue
			}
			if len(files) >= maxFiles {
				return ErrLimit
			}
			files[f.GetName()] = f
			set.File = append(set.File, f)
		}
		return nil
	}
	for _, svc := range services {
		name := svc.GetName()
		if name == "grpc.reflection.v1.ServerReflection" || name == "grpc.reflection.v1alpha.ServerReflection" || advertised[name] {
			continue
		}
		if len(name) > 512 || !protoreflect.FullName(name).IsValid() {
			return nil, ErrSchema
		}
		advertised[name] = true
		if err := fetch(&ref.ServerReflectionRequest{MessageRequest: &ref.ServerReflectionRequest_FileContainingSymbol{FileContainingSymbol: name}}); err != nil {
			return nil, err
		}
	}
	// Some servers return only the requested file. Resolve omitted imports
	// through the same server, never through the filesystem or an import URL.
	for i := 0; i < len(set.File); i++ {
		for _, dep := range set.File[i].Dependency {
			if files[dep] != nil {
				continue
			}
			if err := fetch(&ref.ServerReflectionRequest{MessageRequest: &ref.ServerReflectionRequest_FileByFilename{FileByFilename: dep}}); err != nil {
				return nil, err
			}
			if files[dep] == nil {
				return nil, ErrSchema
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	registry, err := protodesc.NewFiles(set)
	if err != nil {
		return nil, ErrSchema
	}
	return newSchema(registry, advertised)
}
