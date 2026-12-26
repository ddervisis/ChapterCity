package netutil_test

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ddervisis/ChapterCity/internal/netutil"
)

func TestValidateDialAddr(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		policy    netutil.Policy
		ip        string
		wantBlock bool
	}{
		{name: "public allows public ipv4", policy: netutil.PolicyPublic, ip: "1.1.1.1", wantBlock: false},
		{name: "public allows public ipv6", policy: netutil.PolicyPublic, ip: "2606:4700:4700::1111", wantBlock: false},
		{name: "public blocks loopback", policy: netutil.PolicyPublic, ip: "127.0.0.1", wantBlock: true},
		{name: "public blocks mapped loopback", policy: netutil.PolicyPublic, ip: "::ffff:127.0.0.1", wantBlock: true},
		{name: "public blocks rfc1918", policy: netutil.PolicyPublic, ip: "192.168.1.50", wantBlock: true},
		{name: "public blocks docker bridge", policy: netutil.PolicyPublic, ip: "172.18.0.2", wantBlock: true},
		{name: "public blocks aws imds", policy: netutil.PolicyPublic, ip: "169.254.169.254", wantBlock: true},
		{name: "public blocks ipv6 imds", policy: netutil.PolicyPublic, ip: "fd00:ec2::254", wantBlock: true},

		{name: "local allows loopback", policy: netutil.PolicyLocalIntegration, ip: "127.0.0.1", wantBlock: false},
		{name: "local allows rfc1918", policy: netutil.PolicyLocalIntegration, ip: "192.168.1.50", wantBlock: false},
		{name: "local allows docker bridge", policy: netutil.PolicyLocalIntegration, ip: "172.18.0.2", wantBlock: false},
		{name: "local allows public ip", policy: netutil.PolicyLocalIntegration, ip: "1.1.1.1", wantBlock: false},
		{name: "local blocks aws imds", policy: netutil.PolicyLocalIntegration, ip: "169.254.169.254", wantBlock: true},
		{name: "local blocks mapped imds", policy: netutil.PolicyLocalIntegration, ip: "::ffff:169.254.169.254", wantBlock: true},
		{name: "local blocks ecs metadata", policy: netutil.PolicyLocalIntegration, ip: "169.254.170.2", wantBlock: true},
		{name: "local blocks ipv6 imds", policy: netutil.PolicyLocalIntegration, ip: "fd00:ec2::254", wantBlock: true},
		{name: "local blocks unspecified", policy: netutil.PolicyLocalIntegration, ip: "0.0.0.0", wantBlock: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			addr := netip.MustParseAddr(tc.ip)
			err := netutil.ValidateDialAddr(tc.policy, addr)
			if tc.wantBlock && !errors.Is(err, netutil.ErrBlockedIP) {
				t.Fatalf("ValidateDialAddr(%v, %s) = %v, want ErrBlockedIP", tc.policy, tc.ip, err)
			}
			if !tc.wantBlock && err != nil {
				t.Fatalf("ValidateDialAddr(%v, %s) unexpected error: %v", tc.policy, tc.ip, err)
			}
		})
	}
}

func TestHTTPClientsEnforceDialerSSRFPolicy(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	publicClient := netutil.NewPublicHTTPClient(2 * time.Second)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := publicClient.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, netutil.ErrBlockedIP) {
		t.Fatalf("publicClient.Do(loopback) err = %v, want ErrBlockedIP", err)
	}

	localClient := netutil.NewLocalIntegrationHTTPClient(2 * time.Second)
	req2, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp2, err := localClient.Do(req2)
	if err != nil {
		t.Fatalf("localClient.Do(loopback) unexpected error: %v", err)
	}
	defer func() { _ = resp2.Body.Close() }()

	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("localClient status = %d, want 200", resp2.StatusCode)
	}
}

func TestOutboundHTTPUsesNetutil(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..")
	scanDirs := []string{
		filepath.Join(repoRoot, "cmd"),
		filepath.Join(repoRoot, "internal"),
	}

	var violations []string
	for _, root := range scanDirs {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			rel, err := filepath.Rel(repoRoot, path)
			if err != nil {
				return err
			}
			relSlash := filepath.ToSlash(rel)
			if d.IsDir() {
				if relSlash == "internal/netutil" || relSlash == "internal/ent" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}

			fileViolations, err := checkFileOutboundHTTP(path, relSlash)
			if err != nil {
				return err
			}
			violations = append(violations, fileViolations...)
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}

	if len(violations) > 0 {
		t.Fatalf("outbound HTTP must use internal/netutil constructors (NewPublicHTTPClient / NewLocalIntegrationHTTPClient):\n%s",
			strings.Join(violations, "\n"))
	}
}

func checkFileOutboundHTTP(path, relSlash string) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return nil, err
	}

	httpAliases := collectHTTPImportAliases(file)
	if len(httpAliases) == 0 {
		return nil, nil
	}

	var violations []string
	ast.Inspect(file, func(n ast.Node) bool {
		if msg := inspectOutboundHTTPNode(n, httpAliases); msg != "" {
			pos := fset.Position(n.Pos())
			violations = append(violations, relSlash+":"+strconv.Itoa(pos.Line)+": "+msg)
		}
		return true
	})

	return violations, nil
}

func collectHTTPImportAliases(file *ast.File) map[string]struct{} {
	aliases := map[string]struct{}{}
	for _, imp := range file.Imports {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil || importPath != "net/http" {
			continue
		}
		if imp.Name == nil {
			aliases["http"] = struct{}{}
			continue
		}
		if imp.Name.Name != "_" {
			aliases[imp.Name.Name] = struct{}{}
		}
	}
	return aliases
}

func inspectOutboundHTTPNode(n ast.Node, aliases map[string]struct{}) string {
	switch node := n.(type) {
	case *ast.CompositeLit:
		if name, ok := matchHTTPSelector(node.Type, aliases, "Client", "Transport"); ok {
			return "forbidden literal " + name + "{}"
		}
	case *ast.SelectorExpr:
		if name, ok := matchHTTPSelector(node, aliases, "DefaultClient", "DefaultTransport"); ok {
			return "forbidden " + name
		}
	case *ast.CallExpr:
		if name, ok := matchHTTPSelector(node.Fun, aliases, "Get", "Post", "PostForm", "Head"); ok {
			return "forbidden " + name + "()"
		}
		if ident, ok := node.Fun.(*ast.Ident); ok && ident.Name == "new" && len(node.Args) == 1 {
			if name, ok := matchHTTPSelector(node.Args[0], aliases, "Client", "Transport"); ok {
				return "forbidden new(" + name + ")"
			}
		}
	}
	return ""
}

func matchHTTPSelector(expr ast.Expr, aliases map[string]struct{}, names ...string) (string, bool) {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	ident, ok := sel.X.(*ast.Ident)
	if !ok {
		return "", false
	}
	if _, ok := aliases[ident.Name]; !ok {
		return "", false
	}
	if !slices.Contains(names, sel.Sel.Name) {
		return "", false
	}
	return ident.Name + "." + sel.Sel.Name, true
}
