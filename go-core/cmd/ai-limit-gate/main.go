// Command ai-limit-gate checks repository rules before a merge or release.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type check struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Error  string `json:"error,omitempty"`
}

type report struct {
	Passed bool    `json:"passed"`
	Checks []check `json:"checks"`
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, out, stderr io.Writer) int {
	flags := flag.NewFlagSet("ai-limit-gate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	repo := flags.String("repo", ".", "repository root or go-core directory")
	asJSON := flags.Bool("json", false, "print a JSON summary")
	leftovers := flags.Bool("check-untracked-python", true, "reject stale Python directories")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return 1
	}

	root, err := filepath.Abs(*repo)
	if err != nil {
		fmt.Fprintln(stderr, "resolve --repo:", err)
		return 1
	}
	if _, err := os.Stat(filepath.Join(root, "go-core")); errors.Is(err, fs.ErrNotExist) {
		parent := filepath.Dir(root)
		if info, err := os.Stat(filepath.Join(parent, "go-core")); err == nil && info.IsDir() {
			root = parent
		}
	}

	result := report{Passed: true}
	add := func(name string, err error) {
		c := check{Name: name, Passed: err == nil}
		if err != nil {
			c.Error = err.Error()
			result.Passed = false
		}
		result.Checks = append(result.Checks, c)
	}
	add("zero_python_and_non_core", trackedFiles(root))
	add("readonly_boundary", readonlyBoundary(root))
	add("version_parity", versionParity(root))
	add("shell_script_safety", shellSafety(root))
	if *leftovers {
		add("python_leftovers", pythonLeftovers(root))
	}

	if *asJSON {
		if err := json.NewEncoder(out).Encode(result); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	} else {
		for _, c := range result.Checks {
			if c.Passed {
				fmt.Fprintln(out, "PASS", c.Name)
			} else {
				fmt.Fprintf(out, "FAIL %s: %s\n", c.Name, c.Error)
			}
		}
	}
	if !result.Passed {
		return 1
	}
	return 0
}

func trackedFiles(root string) error {
	// NUL delimiters preserve unusual filenames without Git's path quoting.
	data, err := exec.Command("git", "-C", root, "ls-files", "-z").Output()
	if err != nil {
		return fmt.Errorf("check the Git checkout and retry git ls-files: %w", err)
	}
	for entry := range bytes.SplitSeq(data, []byte{0}) {
		path := string(entry)
		switch filepath.Ext(path) {
		case ".js":
			if !strings.HasPrefix(path, "go-core/") && !strings.HasPrefix(path, "menubar/") {
				continue
			}
		case ".py", ".pyc", ".rb", ".pl":
		default:
			continue
		}
		return fmt.Errorf("remove prohibited tracked file %q from Git", path)
	}
	return nil
}

func readonlyBoundary(root string) error {
	core := filepath.Join(root, "go-core")
	gate := filepath.Join(core, "cmd", "ai-limit-gate")
	return filepath.WalkDir(core, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("cannot scan Go sources: %w", err)
		}
		if path == core && !d.IsDir() {
			return fmt.Errorf("expected a source directory at %s", core)
		}
		if path == gate && d.IsDir() {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("cannot read Go source: %w", err)
		}
		if bytes.Contains(data, []byte("ops-console")) || bytes.Contains(data, []byte("ops_console")) {
			return fmt.Errorf("remove the ops-console/ops_console reference from %s", path)
		}
		return nil
	})
}

// Read only package-level string constants, never comments or local variables.
func stringConstants(path string) (map[string]string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("restore a valid Go source file: %w", err)
	}
	values := make(map[string]string)
	for _, decl := range file.Decls {
		group, ok := decl.(*ast.GenDecl)
		if !ok || group.Tok != token.CONST {
			continue
		}
		for _, spec := range group.Specs {
			s := spec.(*ast.ValueSpec)
			for i, name := range s.Names {
				if _, exists := values[name.Name]; exists && name.Name != "_" {
					return nil, fmt.Errorf("remove duplicate %s declaration in %s", name, path)
				}
				if i >= len(s.Values) {
					break
				}
				lit, ok := s.Values[i].(*ast.BasicLit)
				if ok && lit.Kind == token.STRING {
					values[name.Name], err = strconv.Unquote(lit.Value)
					if err != nil {
						return nil, fmt.Errorf("fix %s in %s: %w", name, path, err)
					}
				}
			}
		}
	}
	return values, nil
}

func versionParity(root string) error {
	internal := filepath.Join(root, "go-core", "internal")
	model, err := stringConstants(filepath.Join(internal, "model", "model.go"))
	if err != nil {
		return err
	}
	version := model["Version"]
	if !regexp.MustCompile(`^(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){2}$`).MatchString(version) {
		return errors.New("set Version in model.go to an X.Y.Z string")
	}
	if !regexp.MustCompile(`^[0-9]+$`).MatchString(model["Build"]) {
		return errors.New("set Build in model.go to a string of digits")
	}
	client, err := stringConstants(filepath.Join(internal, "providers", "client.go"))
	if err != nil {
		return err
	}
	if want := "ai-limit/" + version; client["UserAgent"] != want {
		return fmt.Errorf("set UserAgent in client.go to %q", want)
	}
	return nil
}

func shellSafety(root string) error {
	// Match the first comment or inverted invocation on each logical line.
	inverted := regexp.MustCompile(`(^|[[:space:];&|(])#|(^|[[:space:]/;&|(])lipo[[:space:]]+-verify_arch\b`)
	for _, script := range []string{"scripts/release_dual_mac.sh", "menubar/build_app.sh", "install-api-agent.sh", "install.sh"} {
		path := filepath.Join(root, script)
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return fmt.Errorf("cannot inspect script: %w", err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("cannot read script: %w", err)
		}
		if output, err := exec.Command("bash", "-n", path).CombinedOutput(); err != nil {
			return fmt.Errorf("fix bash -n %s: %w %s", script, err, bytes.TrimSpace(output))
		}
		logical := strings.ReplaceAll(string(data), "\\\n", "")
		for line := range strings.SplitSeq(logical, "\n") {
			if strings.HasSuffix(inverted.FindString(line), "-verify_arch") {
				return fmt.Errorf("%s: use lipo <binary> -verify_arch <arch>", script)
			}
		}
	}
	return nil
}

func pythonLeftovers(root string) error {
	for _, dir := range []string{".venv", "ai_limit", "__pycache__", "menubar/__pycache__"} {
		if _, err := os.Lstat(filepath.Join(root, dir)); err == nil {
			return fmt.Errorf("move stale %s out of the repository", dir)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("cannot inspect %s: %w", dir, err)
		}
	}
	return nil
}
