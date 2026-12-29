// Package grpcclient discovers and invokes native gRPC services without
// generated application stubs, external tools or persistent state.
package grpcclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"

	"gorequest/internal/core"
)

const (
	maxFiles   = 64
	maxFile    = 512 << 10
	maxSchema  = 4 << 20
	maxMethods = 512
)

// Fixed errors keep paths, source excerpts, credentials and remote diagnostics
// out of logs and let the desktop provide localized remediation.
var (
	ErrPath     = errors.New("invalid or unreadable project proto path")
	ErrSchema   = errors.New("invalid service definition or missing dependency")
	ErrLimit    = errors.New("gRPC resource limit exceeded")
	ErrTarget   = errors.New("invalid target or non-loopback plaintext")
	ErrPolicy   = errors.New("target policy denied")
	ErrConfirm  = errors.New("target policy requires confirmation")
	ErrMetadata = errors.New("invalid gRPC metadata")
	ErrInput    = errors.New("invalid protobuf JSON or request count")
)

// Method describes one fully qualified /package.Service/Method.
type Method struct {
	Path                             string
	ClientStreaming, ServerStreaming bool
	input, output                    protoreflect.MessageDescriptor
}

// Schema is an immutable, operation-local descriptor registry.
type Schema struct {
	methods map[string]Method
	types   *dynamicpb.Types
}

// Paths lists callable method paths in stable order.
func (s *Schema) Paths() []string {
	var paths []string
	for p := range s.methods {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths
}

// Lookup reports the wire cardinality for a path.
func (s *Schema) Lookup(path string) (Method, bool) {
	m, ok := s.methods[path]
	return m, ok
}

func newSchema(files *protoregistry.Files, advertised map[string]bool) (*Schema, error) {
	s := &Schema{methods: make(map[string]Method), types: dynamicpb.NewTypes(files)}
	var failure error
	files.RangeFiles(func(f protoreflect.FileDescriptor) bool {
		for i := 0; i < f.Services().Len(); i++ {
			svc := f.Services().Get(i)
			name := string(svc.FullName())
			if advertised != nil && !advertised[name] {
				continue
			}
			delete(advertised, name)
			for j := 0; j < svc.Methods().Len(); j++ {
				d := svc.Methods().Get(j)
				path := "/" + name + "/" + string(d.Name())
				if len(s.methods) >= maxMethods || len(path) > 512 {
					failure = ErrLimit
					return false
				}
				s.methods[path] = Method{path, d.IsStreamingClient(), d.IsStreamingServer(), d.Input(), d.Output()}
			}
		}
		return true
	})
	if failure != nil {
		return nil, failure
	}
	if len(s.methods) == 0 || len(advertised) > 0 {
		return nil, ErrSchema
	}
	return s, nil
}

// Load reads a .proto and its imports relative to the project's .gorequest
// directory. Standard imports come from the embedded protobuf descriptors.
func Load(ctx context.Context, root, path string) (*Schema, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return nil, ErrPath
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, ErrPath
	}
	defer dir.Close()
	opened, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		return nil, ErrPath
	}

	var mu sync.Mutex
	var count, total int
	var failure error
	resolver := protocompile.ResolverFunc(func(name string) (protocompile.SearchResult, error) {
		mu.Lock()
		defer mu.Unlock()
		if err := ctx.Err(); err != nil {
			return protocompile.SearchResult{}, err
		}
		if failure != nil {
			return protocompile.SearchResult{}, failure
		}
		count++
		if count > maxFiles {
			failure = ErrLimit
			return protocompile.SearchResult{}, failure
		}
		data, readErr := readProto(dir, name)
		total += len(data)
		if total > maxSchema {
			readErr = ErrLimit
		}
		if readErr != nil {
			failure = readErr
			return protocompile.SearchResult{}, readErr
		}
		return protocompile.SearchResult{Source: bytes.NewReader(data)}, nil
	})
	standard := protocompile.WithStandardImports(protocompile.ResolverFunc(func(string) (protocompile.SearchResult, error) {
		return protocompile.SearchResult{}, protoregistry.NotFound
	}))
	compiler := protocompile.Compiler{MaxParallelism: 2, Resolver: protocompile.CompositeResolver{standard, resolver}}
	roots, err := compiler.Compile(ctx, path)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		mu.Lock()
		defer mu.Unlock()
		if failure != nil {
			return nil, failure
		}
		return nil, ErrSchema
	}
	files := new(protoregistry.Files)
	var add func(protoreflect.FileDescriptor) error
	add = func(f protoreflect.FileDescriptor) error {
		if _, err := files.FindFileByPath(f.Path()); err == nil {
			return nil
		}
		if files.NumFiles() >= maxFiles {
			return ErrLimit
		}
		if err := files.RegisterFile(f); err != nil {
			return ErrSchema
		}
		for i := 0; i < f.Imports().Len(); i++ {
			if err := add(f.Imports().Get(i).FileDescriptor); err != nil {
				return err
			}
		}
		return nil
	}
	if err := add(roots[0]); err != nil {
		return nil, err
	}
	return newSchema(files, nil)
}

func readProto(dir *os.Root, name string) ([]byte, error) {
	clean, err := core.ValidateProjectRelPath(name)
	if err != nil || clean != name || len(name) > 1024 || strings.Contains(name, ":") || !strings.HasSuffix(name, ".proto") {
		return nil, ErrPath
	}
	var path string
	var info os.FileInfo
	for part := range strings.SplitSeq(name, "/") {
		path = filepath.Join(path, part)
		info, err = dir.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return nil, ErrPath
		}
	}
	if !info.Mode().IsRegular() {
		return nil, ErrPath
	}
	if info.Size() > maxFile {
		return nil, ErrLimit
	}
	f, err := dir.Open(path)
	if err != nil {
		return nil, ErrPath
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return nil, ErrPath
	}
	b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, ErrPath
	}
	if len(b) > maxFile {
		return nil, ErrLimit
	}
	return b, nil
}
