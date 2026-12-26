package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Only named functions from this checkout are exposed. The browser never
// supplies a path. Resolve line numbers from the same text shown to the user.
var references = map[string][2]string{
	"breaker":              {"pkg/circuitbreaker/breaker.go", "beforeCall"},
	"recovery":             {"pkg/circuitbreaker/breaker.go", "onSuccess"},
	"call":                 {"pkg/client/client.go", "Call"},
	"chain":                {"pkg/interceptor/interceptor.go", "buildChain"},
	"registry":             {"pkg/registry/etcd/registry.go", "Register"},
	"watch":                {"pkg/client/source.go", "handleWatchEvent"},
	"discover":             {"pkg/client/source.go", "getInstances"},
	"round-robin":          {"pkg/loadbalancer/roundrobin.go", "Pick"},
	"random":               {"pkg/loadbalancer/random.go", "Pick"},
	"weighted-round-robin": {"pkg/loadbalancer/weighted.go", "Pick"},
	"consistent-hash":      {"pkg/loadbalancer/consistent.go", "PickWithOptions"},
	"pool":                 {"pkg/client/source.go", "acquire"},
	"reuse":                {"pkg/pool/pool.go", "GetWithContext"},
	"send":                 {"pkg/transport/tcp/client.go", "SendRequest"},
	"frame":                {"pkg/transport/tcp/codec.go", "EncodeRequest"},
	"header":               {"pkg/protocol/header.go", "Encode"},
	"server":               {"pkg/server/server.go", "HandleRequest"},
	"receive":              {"pkg/transport/tcp/client.go", "readLoop"},
	"handler":              {"examples/playground/node.go", "handlePing"},
	"retry":                {"pkg/interceptor/retry.go", "Retry"},
	"limiter":              {"pkg/ratelimiter/token_bucket.go", "AllowN"},
	"tracing":              {"pkg/interceptor/tracing.go", "TracingClient"},
	"metrics":              {"pkg/interceptor/metrics.go", "Metrics"},
	"protobuf":             {"pkg/codec/protobuf.go", "Encode"},
	"gzip":                 {"pkg/codec/compress.go", "Compress"},
}

type snippet struct {
	Revision string `json:"revision,omitempty"`
	Path     string `json:"path"`
	Func     string `json:"func"`
	Line     int    `json:"line"`
	Code     string `json:"code"`
}

func loadSources() map[string]snippet {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "../..")
	// A dirty checkout may still have an exact match for individual functions.
	head, _ := exec.Command("git", "-C", root, "rev-parse", "--verify", "HEAD").Output()
	revision := strings.TrimSpace(string(head))
	committed := make(map[string][]byte)
	out := make(map[string]snippet)
	for id, ref := range references {
		s := snippet{Path: ref[0], Func: ref[1]}
		data, _ := os.ReadFile(filepath.Join(root, s.Path))
		s.read(data, id)
		if revision != "" && s.Code != "" {
			if _, ok := committed[s.Path]; !ok {
				committed[s.Path], _ = exec.Command("git", "-C", root, "show", revision+":"+s.Path).Output()
			}
			other := snippet{Path: s.Path, Func: s.Func}
			other.read(committed[s.Path], id)
			if s.Line == other.Line && s.Code == other.Code {
				s.Revision = revision
			}
		}
		out[id] = s
	}
	return out
}

func (s *snippet) read(data []byte, id string) {
	if len(data) == 0 {
		return
	}
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, s.Path, data, parser.SkipObjectResolution)
	if err != nil {
		return
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != s.Func {
			continue
		}
		// Some files implement the same interface for several receiver types.
		receiver := map[string]string{"pool": "*discoverySource", "gzip": "*GzipCompressor"}[id]
		if receiver != "" {
			if fn.Recv == nil {
				continue
			}
			recv := fn.Recv.List[0].Type
			if string(data[fs.Position(recv.Pos()).Offset:fs.Position(recv.End()).Offset]) != receiver {
				continue
			}
		}
		pos := fs.Position(fn.Pos())
		s.Line = pos.Line
		s.Code = string(data[pos.Offset:fs.Position(fn.End()).Offset])
		return
	}
}
