// Package main 实现仓库级静态守卫（repoguard），用于拦截 Go 编译器与通用 linter
// 无法覆盖的仓库约定违规，由 `make check-guards` / `make lint` 与 `scripts/verify-baseline.sh` 统一执行。
package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"
)

// violation 表示单条仓库门禁违规记录，包含文件、行号、规则名与可执行修复提示。
type violation struct {
	File    string
	Line    int
	Rule    string
	Message string
}

func (v violation) String() string {
	if v.Line > 0 {
		return fmt.Sprintf("%s:%d: [%s] %s", v.File, v.Line, v.Rule, v.Message)
	}
	return fmt.Sprintf("%s: [%s] %s", v.File, v.Rule, v.Message)
}

func main() {
	root := flag.String("root", ".", "待检查的仓库根目录")
	flag.Parse()

	if err := run(*root, time.Now(), os.Stdout, os.Stderr); err != nil {
		os.Exit(1)
	}
}

// run 执行全部已注册的仓库级守卫规则，并将结果输出到 stdout/stderr。
func run(root string, now time.Time, stdout, stderr io.Writer) error {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "repoguard: 解析根目录失败: %v\n", err)
		return err
	}

	var all []violation
	vZh, err := checkZhComments(absRoot, now)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "repoguard: 执行 zh-comments 检查失败: %v\n", err)
		return err
	}
	all = append(all, vZh...)

	vSQLC, err := checkSQLCInternalOut(absRoot)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "repoguard: 执行 sqlc-internal-out 检查失败: %v\n", err)
		return err
	}
	all = append(all, vSQLC...)

	vDepguard, err := checkDepguardRootGlobs(absRoot)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "repoguard: 执行 depguard-root-glob 检查失败: %v\n", err)
		return err
	}
	all = append(all, vDepguard...)

	vStale, err := checkNoStaleJavaRefs(absRoot)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "repoguard: 执行 no-stale-java-refs 检查失败: %v\n", err)
		return err
	}
	all = append(all, vStale...)

	vGoWork, err := checkGoWorkAllModules(absRoot)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "repoguard: 执行 gowork-all-modules 检查失败: %v\n", err)
		return err
	}
	all = append(all, vGoWork...)

	if len(all) > 0 {
		slices.SortFunc(all, func(a, b violation) int {
			return cmp.Or(
				cmp.Compare(a.File, b.File),
				cmp.Compare(a.Line, b.Line),
				cmp.Compare(a.Rule, b.Rule),
			)
		})
		for _, v := range all {
			_, _ = fmt.Fprintln(stderr, v.String())
		}
		_, _ = fmt.Fprintf(stderr, "repoguard: 共发现 %d 处违规，请按提示修复后再提交。\n", len(all))
		return errors.New("repoguard violations found")
	}

	_, _ = fmt.Fprintln(stdout, "repoguard: 所有仓库门禁检查通过。")
	return nil
}

// 匹配标准 Go 生成文件头（如 sqlc/protobuf 产物）。
var generatedHeaderRe = regexp.MustCompile(`^// Code generated .* DO NOT EDIT\.$`)

// 匹配行级豁免声明，必须同时提供原因、有效期（YYYY-MM-DD）与审批人。
var allowDirectiveRe = regexp.MustCompile(
	`^//\s*repoguard:allow\s+([a-z0-9-]+)\s+reason="([^"]+)"\s+expires="(\d{4}-\d{2}-\d{2})"\s+approved="([^"]+)"\s*$`,
)

// checkZhComments 遍历仓库内所有手写 Go 源码文件，拦截不含任何中文字符的纯英文注释块。
func checkZhComments(root string, now time.Time) ([]violation, error) {
	var violations []violation
	fset := token.NewFileSet()

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if shouldSkipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}

		rel, err := filepath.Rel(root, path)
		if err != nil {
			rel = path
		}
		rel = filepath.ToSlash(rel)

		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return fmt.Errorf("解析 %s 失败: %w", rel, err)
		}
		if isGeneratedFile(f) {
			return nil
		}

		for _, cg := range f.Comments {
			if v, ok := inspectCommentGroup(fset, rel, cg, now); ok {
				violations = append(violations, v)
			}
		}
		return nil
	})
	return violations, err
}

func shouldSkipDir(name string) bool {
	switch name {
	case ".git", "node_modules", "vendor", "dist", ".scratch":
		return true
	default:
		return false
	}
}

// isGeneratedFile 按 Go 官方约定检查 package 声明之前是否存在 "Code generated ... DO NOT EDIT." 注释。
func isGeneratedFile(f *ast.File) bool {
	for _, cg := range f.Comments {
		if cg.Pos() > f.Package {
			break
		}
		for _, c := range cg.List {
			if generatedHeaderRe.MatchString(strings.TrimSpace(c.Text)) {
				return true
			}
		}
	}
	return false
}

// inspectCommentGroup 检查单个注释块是否包含纯英文注释，或存在格式不合法/已过期的豁免指令。
func inspectCommentGroup(fset *token.FileSet, rel string, cg *ast.CommentGroup, now time.Time) (violation, bool) {
	var bodyLines []string
	allowed := false

	for _, c := range cg.List {
		text := strings.TrimSpace(c.Text)
		if strings.HasPrefix(text, "//") && strings.Contains(text, "repoguard:allow") {
			ok, v := validateAllowDirective(fset, rel, c, "zh-comments", now)
			if v != nil {
				return *v, true
			}
			if ok {
				allowed = true
			}
			continue
		}
		if isGoToolDirective(text) {
			continue
		}
		bodyLines = append(bodyLines, stripCommentMarkers(text))
	}

	if allowed || len(bodyLines) == 0 {
		return violation{}, false
	}

	joined := strings.TrimSpace(strings.Join(bodyLines, "\n"))
	if joined == "" {
		return violation{}, false
	}
	if hasASCIILetter(joined) && !hasHanRune(joined) {
		preview := strings.TrimSpace(bodyLines[0])
		if len(preview) > 72 {
			preview = preview[:72] + "..."
		}
		return violation{
			File: rel,
			Line: fset.Position(cg.Pos()).Line,
			Rule: "zh-comments",
			Message: fmt.Sprintf(
				`检测到纯英文注释 %q；本仓手写 Go 注释须使用中文并在关键代码处补充说明（见 AGENTS.md）。若确需临时豁免，请在同注释块追加：// repoguard:allow zh-comments reason="<原因>" expires="YYYY-MM-DD" approved="<审批人>"`,
				preview,
			),
		}, true
	}
	return violation{}, false
}

// validateAllowDirective 校验行级豁免注释是否包含完整的 reason、未过期的 expires 与 approved。
func validateAllowDirective(fset *token.FileSet, rel string, c *ast.Comment, rule string, now time.Time) (bool, *violation) {
	line := fset.Position(c.Pos()).Line
	m := allowDirectiveRe.FindStringSubmatch(strings.TrimSpace(c.Text))
	if m == nil {
		return false, &violation{
			File:    rel,
			Line:    line,
			Rule:    rule,
			Message: `repoguard:allow 格式错误，必须包含 reason="..." expires="YYYY-MM-DD" approved="..." 三项要素`,
		}
	}
	if m[1] != rule {
		return false, nil
	}
	exp, err := time.Parse("2006-01-02", m[3])
	if err != nil {
		return false, &violation{
			File:    rel,
			Line:    line,
			Rule:    rule,
			Message: fmt.Sprintf("repoguard:allow 过期日期 %q 格式非法，须为 YYYY-MM-DD", m[3]),
		}
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if today.After(exp) {
		return false, &violation{
			File:    rel,
			Line:    line,
			Rule:    rule,
			Message: fmt.Sprintf("repoguard:allow 豁免已于 %s 过期，请修复违规或重新评估", m[3]),
		}
	}
	return true, nil
}

// isGoToolDirective 判断单行注释是否为 Go 编译器、静态分析工具或代码生成工具专用指令。
func isGoToolDirective(text string) bool {
	for _, prefix := range []string{
		"//go:",
		"//nolint",
		"// nolint",
		"//+build",
		"// +build",
		"//line ",
		"//export ",
		"//extern ",
	} {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}

func stripCommentMarkers(text string) string {
	switch {
	case strings.HasPrefix(text, "//"):
		return strings.TrimSpace(strings.TrimPrefix(text, "//"))
	case strings.HasPrefix(text, "/*"):
		s := strings.TrimPrefix(text, "/*")
		s = strings.TrimSuffix(s, "*/")
		return strings.TrimSpace(s)
	default:
		return strings.TrimSpace(text)
	}
}

func hasASCIILetter(s string) bool {
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return true
		}
	}
	return false
}

func hasHanRune(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// sqlcConfig 仅解析 sqlc.yaml 中与生成目录边界相关的字段。
type sqlcConfig struct {
	SQL []struct {
		Gen struct {
			Go struct {
				Out string `yaml:"out"`
			} `yaml:"go"`
		} `yaml:"gen"`
	} `yaml:"sql"`
}

// checkSQLCInternalOut 校验 sqlc.yaml 中所有 Go 生成目录均位于功能包私有的 internal/sqlcgen 下，
// 配合 Go 编译器 internal/ 可见性规则防止其他功能包绕过 Service 接口直接导入 sqlc 生成代码。
func checkSQLCInternalOut(root string) ([]violation, error) {
	cfgPath := filepath.Join(root, "sqlc.yaml")
	raw, err := os.ReadFile(cfgPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取 sqlc.yaml 失败: %w", err)
	}

	var cfg sqlcConfig
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("解析 sqlc.yaml 失败: %w", err)
	}

	var violations []violation
	for idx, entry := range cfg.SQL {
		out := strings.Trim(filepath.ToSlash(strings.TrimSpace(entry.Gen.Go.Out)), "/")
		if out == "" {
			continue
		}
		if !strings.HasSuffix(out, "/internal/sqlcgen") {
			violations = append(violations, violation{
				File: "sqlc.yaml",
				Rule: "sqlc-internal-out",
				Message: fmt.Sprintf(
					"第 %d 项 gen.go.out=%q 暴露在功能包私有目录之外，同服务其他包可直接导入绕过 Service 接口；请改为 <功能包路径>/internal/sqlcgen（例如 services/forge-core/internal/<feature>/internal/sqlcgen）",
					idx+1, out,
				),
			})
		}
	}
	return violations, nil
}

// golangciConfig 仅解析 .golangci.yml 中 depguard 规则的文件匹配模式。
type golangciConfig struct {
	Linters struct {
		Settings struct {
			Depguard struct {
				Rules map[string]struct {
					Files []string `yaml:"files"`
				} `yaml:"rules"`
			} `yaml:"depguard"`
		} `yaml:"settings"`
	} `yaml:"linters"`
}

// checkDepguardRootGlobs 校验 .golangci.yml 的 depguard 规则：
// 若某条规则包含 "/**/<dir>/**/*.go"（只匹配子目录），必须同时列出对应的 "/**/<dir>/*.go"，
// 防止模块根目录的 *.go 文件（如 sdk/version.go）静默绕过依赖边界检查。
func checkDepguardRootGlobs(root string) ([]violation, error) {
	cfgPath := filepath.Join(root, ".golangci.yml")
	raw, err := os.ReadFile(cfgPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取 .golangci.yml 失败: %w", err)
	}

	var cfg golangciConfig
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("解析 .golangci.yml 失败: %w", err)
	}

	var violations []violation
	for ruleName, rule := range cfg.Linters.Settings.Depguard.Rules {
		present := make(map[string]bool, len(rule.Files))
		for _, f := range rule.Files {
			present[strings.TrimSpace(f)] = true
		}
		for _, f := range rule.Files {
			trimmed := strings.TrimSpace(f)
			if !strings.HasSuffix(trimmed, "/**/*.go") {
				continue
			}
			// 若是取反排除模式（如 "!**/foo/**/*.go"），则要求配套 "!**/foo/*.go"。
			wantRoot := strings.TrimSuffix(trimmed, "/**/*.go") + "/*.go"
			if !present[wantRoot] {
				violations = append(violations, violation{
					File: ".golangci.yml",
					Rule: "depguard-root-glob",
					Message: fmt.Sprintf(
						"depguard 规则 %q 包含 %q 但缺少根目录匹配 %q，模块顶层 *.go 文件会绕过边界检查；请在 files 中补齐 %q",
						ruleName, trimmed, wantRoot, wantRoot,
					),
				})
			}
		}
	}
	return violations, nil
}

// staleJavaToken 定义已从 Go 重构仓库彻底移除的旧 Java 栈/旧仓库残留标识及其替代规范提示。
type staleJavaToken struct {
	token string
	hint  string
}

var staleJavaTokens = []staleJavaToken{
	{token: "mvnw", hint: "改用 Go 工具链命令（make build / make lint / go test -race）"},
	{token: "Checkstyle", hint: "改用 golangci-lint（含 depguard / forbidigo）"},
	{token: "forge-dependencies", hint: "改用独立的 sdk/go.mod 与按需导入的 Forge SDK 子包"},
	{token: "FORGE_MANIFEST_TOKEN", hint: "改用 GLOSSARY.md 定义的 Service Credential（服务凭证）"},
	{token: "github.com/crane199709/saas-forge/", hint: "改指向当前 Go 仓库 github.com/crane199709/saas-forge-go/"},
}

// checkNoStaleJavaRefs 扫描对外发布的规范与脚手架模板（docs/standards、sub-app-kit/templates），
// 防止从旧仓库迁移文档或模板时遗留 Maven/Checkstyle/FORGE_MANIFEST_TOKEN 或旧仓库链接。
func checkNoStaleJavaRefs(root string) ([]violation, error) {
	scanDirs := []string{
		filepath.Join(root, "docs", "standards"),
		filepath.Join(root, "frontend", "packages", "sub-app-kit", "templates"),
	}

	var violations []violation
	for _, base := range scanDirs {
		if _, err := os.Stat(base); errors.Is(err, os.ErrNotExist) {
			continue
		}
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if shouldSkipDir(d.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				rel = path
			}
			rel = filepath.ToSlash(rel)

			lines := strings.Split(string(raw), "\n")
			for i, line := range lines {
				for _, st := range staleJavaTokens {
					if strings.Contains(line, st.token) {
						violations = append(violations, violation{
							File:    rel,
							Line:    i + 1,
							Rule:    "no-stale-java-refs",
							Message: fmt.Sprintf("检测到旧 Java 栈或旧仓库残留 %q；请%s", st.token, st.hint),
						})
					}
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return violations, nil
}

// checkGoWorkAllModules 校验仓库内所有 go.mod 均已在根目录 go.work 的 use 列表中登记，
// 且 go.work 引用的每个目录均存在有效 go.mod。
// Makefile 会以 go.work 为单一事实来源自动遍历子模块执行 build/lint/test，本守卫防止新拆出的子模块漏登导致门禁失明。
func checkGoWorkAllModules(root string) ([]violation, error) {
	workPath := filepath.Join(root, "go.work")
	raw, err := os.ReadFile(workPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取 go.work 失败: %w", err)
	}

	usedDirs := parseGoWorkUseDirs(string(raw))
	modDirs := make(map[string]bool)

	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if shouldSkipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "go.mod" {
			return nil
		}
		dir := filepath.Dir(path)
		rel, relErr := filepath.Rel(root, dir)
		if relErr != nil {
			return relErr
		}
		modDirs[normalizeWorkDir(rel)] = true
		return nil
	})
	if err != nil {
		return nil, err
	}

	var violations []violation
	for modDir := range modDirs {
		if !usedDirs[modDir] {
			entry := modDir
			if entry != "." {
				entry = "./" + entry
			}
			violations = append(violations, violation{
				File: "go.work",
				Rule: "gowork-all-modules",
				Message: fmt.Sprintf(
					"发现未纳入 go.work 的 Go 模块 %q；请将其加入 go.work 的 use 列表（%s），使其自动纳入 Makefile 多模块 build/lint/test 门禁",
					modDir+"/go.mod", entry,
				),
			})
		}
	}
	for usedDir := range usedDirs {
		if !modDirs[usedDir] {
			violations = append(violations, violation{
				File:    "go.work",
				Rule:    "gowork-all-modules",
				Message: fmt.Sprintf("go.work 声明了目录 %q，但未找到对应的 go.mod；请移除无效条目或补齐模块定义", usedDir),
			})
		}
	}
	return violations, nil
}

// parseGoWorkUseDirs 解析 go.work 中的单行 use 与多行 use (...) 块，返回归一化后的相对目录集合。
func parseGoWorkUseDirs(content string) map[string]bool {
	dirs := make(map[string]bool)
	inUseBlock := false
	for _, rawLine := range strings.Split(content, "\n") {
		if idx := strings.Index(rawLine, "//"); idx >= 0 {
			rawLine = rawLine[:idx]
		}
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if inUseBlock {
			if line == ")" {
				inUseBlock = false
				continue
			}
			if fields := strings.Fields(line); len(fields) > 0 {
				dirs[normalizeWorkDir(strings.Trim(fields[0], `"`))] = true
			}
			continue
		}
		if strings.HasPrefix(line, "use") {
			rest := strings.TrimSpace(strings.TrimPrefix(line, "use"))
			if rest == "(" {
				inUseBlock = true
				continue
			}
			if strings.HasPrefix(rest, "(") && strings.HasSuffix(rest, ")") {
				inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(rest, "("), ")"))
				if inner != "" {
					dirs[normalizeWorkDir(strings.Trim(inner, `"`))] = true
				}
				continue
			}
			if fields := strings.Fields(rest); len(fields) > 0 {
				dirs[normalizeWorkDir(strings.Trim(fields[0], `"`))] = true
			}
		}
	}
	return dirs
}

func normalizeWorkDir(raw string) string {
	cleaned := filepath.ToSlash(filepath.Clean(strings.TrimSpace(raw)))
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "" {
		return "."
	}
	return cleaned
}
