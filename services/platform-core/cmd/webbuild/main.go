// Command webbuild assembles the web UI from apps/web/src (index.html + styles.css + app.js)
// into a single self-contained apps/web/dist/index.html.
//
// The result is a real build step, not a copy: it inlines the stylesheet and script,
// stamps a build id into <meta name="fasteda-build">, rejects malformed sources, and
// syntax-checks app.js with node when node is installed. The output is deterministic
// for a given source tree and build id.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	cssTag   = `<link rel="stylesheet" href="styles.css" />`
	jsTag    = `<script src="app.js"></script>`
	buildTag = `@@BUILD@@`
)

func fail(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "webbuild: "+format+"\n", a...)
	os.Exit(1)
}

func main() {
	src := flag.String("src", "apps/web/src", "source directory")
	out := flag.String("out", "apps/web/dist", "output directory")
	build := flag.String("build", "dev", "build id stamped into the page")
	flag.Parse()

	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(*src, name))
		if err != nil {
			fail("%v", err)
		}
		return string(b)
	}
	html, css, js := read("index.html"), read("styles.css"), read("app.js")

	for _, t := range []string{cssTag, jsTag, buildTag} {
		if strings.Count(html, t) != 1 {
			fail("index.html must contain %q exactly once", t)
		}
	}
	if strings.Contains(js, "</script") {
		fail("app.js contains \"</script\" which would break inlining")
	}
	if strings.Contains(css, "</style") {
		fail("styles.css contains \"</style\" which would break inlining")
	}
	if strings.TrimSpace(*build) == "" || strings.ContainsAny(*build, "\"<> \n") {
		fail("invalid -build value")
	}

	if node, err := exec.LookPath("node"); err == nil {
		cmd := exec.Command(node, "--check", filepath.Join(*src, "app.js"))
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			fail("app.js syntax check failed:\n%s", stderr.String())
		}
	} else {
		fmt.Fprintln(os.Stderr, "webbuild: node not found, skipping JS syntax check")
	}

	html = strings.Replace(html, cssTag, "<style>\n"+css+"</style>", 1)
	html = strings.Replace(html, jsTag, "<script>\n"+js+"</script>", 1)
	html = strings.Replace(html, buildTag, *build, 1)

	if err := os.MkdirAll(*out, 0o755); err != nil {
		fail("%v", err)
	}
	dst := filepath.Join(*out, "index.html")
	if err := os.WriteFile(dst, []byte(html), 0o644); err != nil {
		fail("%v", err)
	}
	fmt.Printf("Built %s (%d bytes, build %s) from %s\n", dst, len(html), *build, *src)
}
