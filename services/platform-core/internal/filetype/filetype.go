package filetype

import (
	"path/filepath"
	"strings"
)

type Kind string

const (
	KindFolder Kind = "folder"
	KindText   Kind = "text"
	KindImage  Kind = "image"
	KindPDF    Kind = "pdf"
	KindOffice Kind = "office"
	KindBinary Kind = "binary"
)

func Ext(name string) string {
	return strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
}

// 可在线编辑的纯文本扩展名（含常见源码、配置、标记语言）。
var textExts = func() map[string]bool {
	m := map[string]bool{}
	for _, e := range strings.Fields(`txt text md markdown mdx rst adoc tex log
		csv tsv json jsonl ndjson json5 xml yaml yml toml ini conf cfg properties env
		html htm xhtml css scss sass less
		js mjs cjs jsx ts tsx vue svelte
		go py rb php pl lua r java kt kts scala groovy gradle swift dart cs fs vb
		c h cc cpp cxx hpp hh m mm rs zig nim
		sh bash zsh fish bat cmd ps1 psm1
		sql graphql gql proto
		diff patch gitignore gitattributes editorconfig dockerignore npmrc
		lock srt vtt ics`) {
		m[e] = true
	}
	return m
}()

// 没有扩展名但明确是文本的常见文件名（小写比较）。
var textNames = func() map[string]bool {
	m := map[string]bool{}
	for _, n := range strings.Fields(`makefile dockerfile readme license licence changelog authors notice
		contributors copying todo gemfile rakefile procfile vagrantfile jenkinsfile
		.gitignore .gitattributes .editorconfig .env .dockerignore .npmrc .bashrc .zshrc .profile
		.prettierrc .eslintrc .babelrc .htaccess`) {
		m[n] = true
	}
	return m
}()

func KindOf(name string) Kind {
	ext := Ext(name)
	switch ext {
	case "png", "jpg", "jpeg", "gif", "webp", "svg", "bmp":
		return KindImage
	case "pdf":
		return KindPDF
	case "doc", "docx", "xls", "xlsx", "ppt", "pptx", "odt", "ods", "odp":
		return KindOffice
	}
	if textExts[ext] {
		return KindText
	}
	if textNames[strings.ToLower(filepath.Base(name))] {
		return KindText
	}
	return KindBinary
}

func MimeOf(name string) string {
	switch Ext(name) {
	case "txt":
		return "text/plain; charset=utf-8"
	case "md", "markdown":
		return "text/markdown; charset=utf-8"
	case "csv":
		return "text/csv; charset=utf-8"
	case "json":
		return "application/json"
	case "html", "htm":
		return "text/html; charset=utf-8"
	case "png":
		return "image/png"
	case "jpg", "jpeg":
		return "image/jpeg"
	case "gif":
		return "image/gif"
	case "webp":
		return "image/webp"
	case "svg":
		return "image/svg+xml"
	case "pdf":
		return "application/pdf"
	case "docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case "xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case "pptx":
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	case "doc":
		return "application/msword"
	case "xls":
		return "application/vnd.ms-excel"
	case "ppt":
		return "application/vnd.ms-powerpoint"
	default:
		if KindOf(name) == KindText {
			return "text/plain; charset=utf-8"
		}
		return "application/octet-stream"
	}
}

// Lang 返回编辑器使用的语言标识（用于语法高亮与工具栏）。
func Lang(name string) string {
	switch Ext(name) {
	case "md", "markdown", "mdx":
		return "markdown"
	case "json", "json5", "jsonl", "ndjson":
		return "json"
	case "csv":
		return "csv"
	case "tsv":
		return "tsv"
	case "html", "htm", "xhtml", "vue", "svelte":
		return "html"
	case "xml", "ics":
		return "xml"
	case "yaml", "yml":
		return "yaml"
	case "toml", "ini", "conf", "cfg", "properties", "env":
		return "ini"
	case "css", "scss", "sass", "less":
		return "css"
	case "js", "mjs", "cjs", "jsx", "ts", "tsx":
		return "js"
	case "py", "rb", "pl", "r", "lua":
		return "py"
	case "sh", "bash", "zsh", "fish", "bat", "cmd", "ps1", "psm1":
		return "sh"
	case "sql":
		return "sql"
	case "go", "java", "kt", "kts", "scala", "groovy", "gradle", "swift", "dart", "cs", "fs", "c", "h", "cc", "cpp", "cxx", "hpp", "hh", "m", "mm", "rs", "zig", "php", "proto", "graphql", "gql":
		return "c"
	case "diff", "patch":
		return "diff"
	}
	switch strings.ToLower(filepath.Base(name)) {
	case "makefile", "dockerfile", ".bashrc", ".zshrc", ".profile":
		return "sh"
	}
	return "text"
}

func CanBuiltinEdit(name string) bool { return KindOf(name) == KindText }

func NeedsDocumentServer(name string) bool { return KindOf(name) == KindOffice }
