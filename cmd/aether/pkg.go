package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"aether/compiler"
)

type pkgMeta struct {
	Name        string `json:"name"`
	URL         string `json:"url"`
	Ref         string `json:"ref,omitempty"`
	InstalledAt string `json:"installed_at"`
}

// normalizePkgURL 将常见简写或完整链接规范化为 git 可克隆的 URL、可选分支/标签以及包名。
// 支持示例：
//   - github/test/test.git        -> https://github.com/test/test.git, name="test"
//   - github.com/user/repo        -> https://github.com/user/repo.git, name="repo"
//   - gitlab/user/repo.git@v1.0   -> https://gitlab.com/user/repo.git, ref="v1.0", name="repo"
//   - gitee/user/repo             -> https://gitee.com/user/repo.git, name="repo"
//   - user/repo                   -> https://github.com/user/repo.git, name="repo"
//   - https://.../foo.git         -> https://.../foo.git, name="foo"
//   - /local/path/to/repo         -> /local/path/to/repo, name="repo"
func normalizePkgURL(raw string) (cloneURL, ref, pkgName string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", "", fmt.Errorf("缺少仓库链接")
	}

	// 提取尾部 @ref（忽略 git@host:... 中的 @）
	if !strings.HasPrefix(s, "git@") {
		if idx := strings.LastIndex(s, "@"); idx > 0 {
			after := s[idx+1:]
			if !strings.Contains(after, "/") && !strings.Contains(after, ":") {
				ref = after
				s = s[:idx]
			}
		}
	} else {
		// git@github.com:user/repo.git@v1
		if colon := strings.Index(s, ":"); colon > 0 {
			if idx := strings.LastIndex(s[colon:], "@"); idx > 0 {
				ref = s[colon+idx+1:]
				s = s[:colon+idx]
			}
		}
	}

	// 本地路径直接保留
	if st, serr := os.Stat(s); serr == nil && st.IsDir() {
		abs, _ := filepath.Abs(s)
		cloneURL = abs
		pkgName = derivePkgName(abs)
		return cloneURL, ref, pkgName, nil
	}

	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "https://"),
		strings.HasPrefix(lower, "http://"),
		strings.HasPrefix(lower, "ssh://"),
		strings.HasPrefix(lower, "file://"),
		strings.HasPrefix(s, "git@"):
		cloneURL = s
	case strings.HasPrefix(lower, "github/"):
		cloneURL = "https://github.com/" + s[len("github/"):]
	case strings.HasPrefix(lower, "gitlab/"):
		cloneURL = "https://gitlab.com/" + s[len("gitlab/"):]
	case strings.HasPrefix(lower, "gitee/"):
		cloneURL = "https://gitee.com/" + s[len("gitee/"):]
	case strings.HasPrefix(lower, "github.com/"),
		strings.HasPrefix(lower, "gitlab.com/"),
		strings.HasPrefix(lower, "gitee.com/"),
		strings.HasPrefix(lower, "bitbucket.org/"):
		cloneURL = "https://" + s
	case strings.Count(s, "/") == 1 && !strings.Contains(s, " "):
		// user/repo 简写默认指向 GitHub
		cloneURL = "https://github.com/" + s
	default:
		// 其他形如 domain.tld/owner/repo 的形式自动补 https://
		if strings.Contains(s, "/") && strings.Contains(strings.SplitN(s, "/", 2)[0], ".") {
			cloneURL = "https://" + s
		} else {
			return "", "", "", fmt.Errorf("无法识别的库链接 %q（示例：github/user/repo.git 或 https://github.com/user/repo.git）", raw)
		}
	}

	if (strings.HasPrefix(cloneURL, "https://") || strings.HasPrefix(cloneURL, "http://")) &&
		!strings.HasSuffix(strings.ToLower(cloneURL), ".git") {
		cloneURL = strings.TrimRight(cloneURL, "/") + ".git"
	}

	pkgName = derivePkgName(cloneURL)
	if pkgName == "" {
		return "", "", "", fmt.Errorf("无法从链接 %q 推断包名，请使用 --as <包名> 指定", raw)
	}
	return cloneURL, ref, pkgName, nil
}

func derivePkgName(u string) string {
	s := strings.TrimRight(u, "/\\")
	if i := strings.LastIndexAny(s, "/\\:"); i >= 0 {
		s = s[i+1:]
	}
	s = strings.TrimSuffix(s, ".git")
	s = strings.ReplaceAll(s, "-", "_")
	return s
}

func validPkgName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	return !strings.ContainsAny(name, `/\:*?"<>| `)
}

func cmdInstall(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法：aether install <仓库链接> [--as <包名>]")
		fmt.Fprintln(os.Stderr, "      aether install --list")
		fmt.Fprintln(os.Stderr, "示例：aether install github/test/test.git")
		fmt.Fprintln(os.Stderr, "      aether install https://github.com/user/mylib.git@v1.0.0")
		return 2
	}
	var rawURL, customName string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--list", "-l":
			return cmdListPkgs()
		case "--as":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "--as 需要提供包名")
				return 2
			}
			i++
			customName = args[i]
		default:
			if strings.HasPrefix(args[i], "-") {
				fmt.Fprintf(os.Stderr, "未知选项 %s\n", args[i])
				return 2
			}
			if rawURL == "" {
				rawURL = args[i]
			}
		}
	}
	if rawURL == "" {
		fmt.Fprintln(os.Stderr, "请提供要安装的第三方库链接")
		return 2
	}

	cloneURL, ref, pkgName, err := normalizePkgURL(rawURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误：%v\n", err)
		return 1
	}
	if customName != "" {
		pkgName = customName
	}
	if !validPkgName(pkgName) {
		fmt.Fprintf(os.Stderr, "错误：包名 %q 不合法\n", pkgName)
		return 1
	}

	if _, err := exec.LookPath("git"); err != nil {
		fmt.Fprintln(os.Stderr, "错误：未找到 git 命令，请先安装 Git 并加入 PATH")
		return 1
	}

	pkgRoot := compiler.PackagesDir()
	if err := os.MkdirAll(pkgRoot, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "错误：无法创建包目录 %s：%v\n", pkgRoot, err)
		return 1
	}
	dest := filepath.Join(pkgRoot, pkgName)

	if st, err := os.Stat(dest); err == nil && st.IsDir() {
		fmt.Printf("包 %s 已存在，正在更新（%s）...\n", pkgName, cloneURL)
		if err := runGit(dest, "pull", "--ff-only"); err != nil {
			fmt.Fprintf(os.Stderr, "更新失败，将重新拉取：%v\n", err)
			if rerr := os.RemoveAll(dest); rerr != nil {
				fmt.Fprintf(os.Stderr, "无法清理旧目录 %s：%v\n", dest, rerr)
				return 1
			}
			if err := gitClonePkg(cloneURL, ref, dest); err != nil {
				fmt.Fprintf(os.Stderr, "安装失败：%v\n", err)
				return 1
			}
		}
	} else {
		fmt.Printf("正在安装 %s <- %s ...\n", pkgName, cloneURL)
		if err := gitClonePkg(cloneURL, ref, dest); err != nil {
			fmt.Fprintf(os.Stderr, "安装失败：%v\n", err)
			return 1
		}
	}

	meta := pkgMeta{
		Name:        pkgName,
		URL:         cloneURL,
		Ref:         ref,
		InstalledAt: time.Now().Format(time.RFC3339),
	}
	if data, merr := json.MarshalIndent(meta, "", "  "); merr == nil {
		_ = os.WriteFile(filepath.Join(dest, ".aether-pkg.json"), data, 0o644)
	}

	mods := discoverAeModules(dest, pkgName)
	fmt.Printf("已安装 %s 到 %s\n", pkgName, dest)
	if len(mods) > 0 {
		fmt.Printf("可导入模块：%s\n", strings.Join(mods, "、"))
	} else {
		fmt.Printf("提示：在代码中使用 import %s 导入该库\n", pkgName)
	}
	return 0
}

func gitClonePkg(cloneURL, ref, dest string) error {
	args := []string{"clone", "--depth", "1"}
	if ref != "" {
		args = append(args, "--branch", ref)
	}
	args = append(args, cloneURL, dest)
	return runGit("", args...)
}

func runGit(dir string, args ...string) error {
	c := exec.Command("git", args...)
	if dir != "" {
		c.Dir = dir
	}
	out, err := c.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%v\n%s", err, msg)
		}
		return err
	}
	return nil
}

func discoverAeModules(dest, pkgName string) []string {
	var found []string
	seen := map[string]bool{}
	add := func(m string) {
		if !seen[m] {
			seen[m] = true
			found = append(found, m)
		}
	}
	// 检查顶层、src/、lib/ 下的 .ae 文件
	for _, sub := range []string{"", "src", "lib"} {
		base := dest
		if sub != "" {
			base = filepath.Join(dest, sub)
		}
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".ae") {
				continue
			}
			stem := strings.TrimSuffix(e.Name(), ".ae")
			if stem == pkgName || stem == "init" {
				add(pkgName)
			} else {
				add(pkgName + "." + stem)
			}
		}
	}
	sort.Strings(found)
	return found
}

func cmdListPkgs() int {
	pkgRoot := compiler.PackagesDir()
	entries, err := os.ReadDir(pkgRoot)
	if err != nil {
		if os.IsNotExist(err) {
			fmt.Printf("尚未安装第三方库（包目录：%s）\n", pkgRoot)
			return 0
		}
		fmt.Fprintf(os.Stderr, "无法读取包目录 %s：%v\n", pkgRoot, err)
		return 1
	}
	var count int
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		count++
		dir := filepath.Join(pkgRoot, e.Name())
		var meta pkgMeta
		if raw, rerr := os.ReadFile(filepath.Join(dir, ".aether-pkg.json")); rerr == nil && json.Unmarshal(raw, &meta) == nil && meta.URL != "" {
			if meta.Ref != "" {
				fmt.Printf("  %-20s %s @ %s\n", e.Name(), meta.URL, meta.Ref)
			} else {
				fmt.Printf("  %-20s %s\n", e.Name(), meta.URL)
			}
		} else {
			fmt.Printf("  %-20s %s\n", e.Name(), dir)
		}
	}
	if count == 0 {
		fmt.Printf("尚未安装第三方库（包目录：%s）\n", pkgRoot)
	}
	return 0
}

func cmdUninstall(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法：aether uninstall <包名>")
		return 2
	}
	pkgName := args[0]
	if !validPkgName(pkgName) {
		fmt.Fprintf(os.Stderr, "错误：包名 %q 不合法\n", pkgName)
		return 1
	}
	dest := filepath.Join(compiler.PackagesDir(), pkgName)
	if _, err := os.Stat(dest); os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "未找到已安装的包 %s\n", pkgName)
		return 1
	}
	if err := os.RemoveAll(dest); err != nil {
		fmt.Fprintf(os.Stderr, "卸载失败：%v\n", err)
		return 1
	}
	fmt.Printf("已卸载 %s\n", pkgName)
	return 0
}
