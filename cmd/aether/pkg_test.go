package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aether/assets"
	"aether/compiler"
)

func TestNormalizePkgURL(t *testing.T) {
	cases := []struct {
		in      string
		wantURL string
		wantRef string
		wantPkg string
	}{
		{"github/test/test.git", "https://github.com/test/test.git", "", "test"},
		{"github/test/my-lib.git", "https://github.com/test/my-lib.git", "", "my_lib"},
		{"github.com/alice/mathlib", "https://github.com/alice/mathlib.git", "", "mathlib"},
		{"https://github.com/alice/mathlib.git@v1.2.0", "https://github.com/alice/mathlib.git", "v1.2.0", "mathlib"},
		{"alice/coolpkg", "https://github.com/alice/coolpkg.git", "", "coolpkg"},
		{"gitee/org/demo", "https://gitee.com/org/demo.git", "", "demo"},
		{"gitlab/org/demo.git@main", "https://gitlab.com/org/demo.git", "main", "demo"},
	}
	for _, tc := range cases {
		u, ref, pkg, err := normalizePkgURL(tc.in)
		if err != nil {
			t.Fatalf("normalizePkgURL(%q) 出错：%v", tc.in, err)
		}
		if u != tc.wantURL || ref != tc.wantRef || pkg != tc.wantPkg {
			t.Errorf("normalizePkgURL(%q) = (%q, %q, %q)，期望 (%q, %q, %q)",
				tc.in, u, ref, pkg, tc.wantURL, tc.wantRef, tc.wantPkg)
		}
	}
}

func TestInstallAndImportLocalGitRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("环境中没有 git")
	}
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "hello_pkg")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	libSrc := "def greet(name: str) -> str:\n    return f\"Hello, {name}!\"\n"
	if err := os.WriteFile(filepath.Join(repoDir, "hello_pkg.ae"), []byte(libSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init"},
		{"config", "user.name", "test"},
		{"config", "user.email", "test@example.com"},
		{"add", "."},
		{"commit", "-m", "init"},
	} {
		if err := runGit(repoDir, args...); err != nil {
			t.Fatalf("git %v 失败：%v", args, err)
		}
	}

	pkgRoot := filepath.Join(tmp, "packages")
	t.Setenv("AETHER_PACKAGES", pkgRoot)

	if code := cmdInstall([]string{repoDir}); code != 0 {
		t.Fatalf("cmdInstall 返回 %d", code)
	}

	// 验证编译器可以直接 import 刚安装的第三方包
	mainFile := filepath.Join(tmp, "app.ae")
	appSrc := "import hello_pkg\nprint(hello_pkg.greet(\"Aether\"))\n"
	if err := os.WriteFile(mainFile, []byte(appSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	diag := &compiler.Diagnostics{}
	prog := compiler.Load(mainFile, assets.Lib(), diag)
	if diag.HasErrors() {
		t.Fatalf("加载已安装的第三方包失败：\n%s", diag.Format(false))
	}
	goSrc, err := compiler.Compile(prog, false, compiler.GenOptions{})
	if err != nil {
		t.Fatalf("编译失败：%v", err)
	}
	if !strings.Contains(goSrc, "Hello, ") {
		t.Fatalf("生成的 Go 代码中未找到第三方库函数体")
	}

	// 验证卸载
	if code := cmdUninstall([]string{"hello_pkg"}); code != 0 {
		t.Fatalf("cmdUninstall 返回 %d", code)
	}
	if _, err := os.Stat(filepath.Join(pkgRoot, "hello_pkg")); !os.IsNotExist(err) {
		t.Fatalf("卸载后包目录仍然存在")
	}
}
