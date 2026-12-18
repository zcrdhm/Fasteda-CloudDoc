package syncclient

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// docFamily reports which desktop office component should open this file.
// Empty means "use the operating system's default application".
func docFamily(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".doc", ".docx", ".wps", ".rtf", ".odt", ".dot", ".dotx":
		return "word"
	case ".xls", ".xlsx", ".et", ".ods", ".csv", ".xlt", ".xltx":
		return "sheet"
	case ".ppt", ".pptx", ".dps", ".odp", ".pot", ".potx":
		return "slide"
	}
	return ""
}

type editorCand struct {
	Look string // executable name on PATH
	Path string // absolute path, or a glob (* / ?)
}

type editorSpec struct {
	Family string
	Label  string
	Exe    string   // if set, this is launched and Cands are only existence checks
	Args   []string // arguments before the file path
	Cands  []editorCand
}

// editorSpecs is the search order: WPS, then Microsoft Office, then LibreOffice.
var editorSpecs = builtinEditorSpecs()

func builtinEditorSpecs() []editorSpec {
	switch runtime.GOOS {
	case "windows":
		return windowsEditorSpecs()
	case "darwin":
		return darwinEditorSpecs()
	default:
		return linuxEditorSpecs()
	}
}

func linuxEditorSpecs() []editorSpec {
	bin := func(name, file string) []editorCand {
		return []editorCand{
			{Look: name},
			{Path: "/usr/bin/" + name},
			{Path: "/opt/kingsoft/wps-office/office6/" + file},
			{Path: "/usr/lib/office6/" + file},
		}
	}
	libre := []editorCand{{Look: "libreoffice"}, {Look: "soffice"}, {Path: "/usr/bin/libreoffice"}, {Path: "/usr/bin/soffice"}}
	return []editorSpec{
		{Family: "word", Label: "WPS 文字", Cands: bin("wps", "wps")},
		{Family: "word", Label: "LibreOffice", Cands: libre},
		{Family: "sheet", Label: "WPS 表格", Cands: bin("et", "et")},
		{Family: "sheet", Label: "LibreOffice", Cands: libre},
		{Family: "slide", Label: "WPS 演示", Cands: bin("wpp", "wpp")},
		{Family: "slide", Label: "LibreOffice", Cands: libre},
	}
}

func windowsEditorSpecs() []editorSpec {
	pf := os.Getenv("ProgramFiles")
	if pf == "" {
		pf = `C:\Program Files`
	}
	pf86 := os.Getenv("ProgramFiles(x86)")
	if pf86 == "" {
		pf86 = `C:\Program Files (x86)`
	}
	local := os.Getenv("LOCALAPPDATA")
	var roots []string
	for _, r := range []string{pf, pf86, local} {
		if r != "" {
			roots = append(roots, r)
		}
	}
	wps := func(exe string) []editorCand {
		var cs []editorCand
		for _, r := range roots {
			cs = append(cs, editorCand{Path: filepath.Join(r, "Kingsoft", "WPS Office", "*", "office6", exe)})
		}
		cs = append(cs, editorCand{Look: exe})
		return cs
	}
	office := func(exe string) []editorCand {
		var cs []editorCand
		for _, r := range []string{pf, pf86} {
			for _, rel := range []string{
				filepath.Join("Microsoft Office", "root", "Office16", exe),
				filepath.Join("Microsoft Office", "Office16", exe),
				filepath.Join("Microsoft Office", "root", "Office15", exe),
				filepath.Join("Microsoft Office", "Office15", exe),
			} {
				cs = append(cs, editorCand{Path: filepath.Join(r, rel)})
			}
		}
		cs = append(cs, editorCand{Look: exe})
		return cs
	}
	libre := []editorCand{
		{Path: filepath.Join(pf, "LibreOffice", "program", "soffice.exe")},
		{Path: filepath.Join(pf86, "LibreOffice", "program", "soffice.exe")},
		{Look: "soffice"},
	}
	return []editorSpec{
		{Family: "word", Label: "WPS 文字", Cands: wps("wps.exe")},
		{Family: "word", Label: "Microsoft Word", Cands: office("WINWORD.EXE")},
		{Family: "word", Label: "LibreOffice", Cands: libre},
		{Family: "sheet", Label: "WPS 表格", Cands: wps("et.exe")},
		{Family: "sheet", Label: "Microsoft Excel", Cands: office("EXCEL.EXE")},
		{Family: "sheet", Label: "LibreOffice", Cands: libre},
		{Family: "slide", Label: "WPS 演示", Cands: wps("wpp.exe")},
		{Family: "slide", Label: "Microsoft PowerPoint", Cands: office("POWERPNT.EXE")},
		{Family: "slide", Label: "LibreOffice", Cands: libre},
	}
}

func darwinEditorSpecs() []editorSpec {
	openApp := func(family, label, app string, bundles ...string) editorSpec {
		var cs []editorCand
		for _, b := range bundles {
			cs = append(cs, editorCand{Path: b})
		}
		return editorSpec{Family: family, Label: label, Exe: "open", Args: []string{"-a", app}, Cands: cs}
	}
	return []editorSpec{
		openApp("word", "WPS 文字", "wpsoffice", "/Applications/wpsoffice.app", "/Applications/WPS Office.app"),
		openApp("word", "Microsoft Word", "Microsoft Word", "/Applications/Microsoft Word.app"),
		openApp("word", "LibreOffice", "LibreOffice", "/Applications/LibreOffice.app"),
		openApp("sheet", "WPS 表格", "wpsoffice", "/Applications/wpsoffice.app", "/Applications/WPS Office.app"),
		openApp("sheet", "Microsoft Excel", "Microsoft Excel", "/Applications/Microsoft Excel.app"),
		openApp("sheet", "LibreOffice", "LibreOffice", "/Applications/LibreOffice.app"),
		openApp("slide", "WPS 演示", "wpsoffice", "/Applications/wpsoffice.app", "/Applications/WPS Office.app"),
		openApp("slide", "Microsoft PowerPoint", "Microsoft PowerPoint", "/Applications/Microsoft PowerPoint.app"),
		openApp("slide", "LibreOffice", "LibreOffice", "/Applications/LibreOffice.app"),
	}
}

func resolveCand(c editorCand) string {
	if c.Look != "" {
		if p, err := exec.LookPath(c.Look); err == nil {
			return p
		}
	}
	if c.Path == "" {
		return ""
	}
	if strings.ContainsAny(c.Path, "*?[") {
		ms, _ := filepath.Glob(c.Path)
		sort.Strings(ms)
		for i := len(ms) - 1; i >= 0; i-- {
			if pathExists(ms[i]) {
				return ms[i]
			}
		}
		return ""
	}
	if pathExists(c.Path) {
		return c.Path
	}
	return ""
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// findEditor returns the first installed application for the family.
func findEditor(family string) (exe string, args []string, label string, ok bool) {
	for _, sp := range editorSpecs {
		if sp.Family != family {
			continue
		}
		for _, c := range sp.Cands {
			if resolveCand(c) == "" {
				continue
			}
			if sp.Exe != "" {
				return sp.Exe, append([]string{}, sp.Args...), sp.Label, true
			}
			return resolveCand(c), append([]string{}, sp.Args...), sp.Label, true
		}
	}
	return "", nil, "", false
}

// OpenInLocalEditor opens a document in WPS if it is installed, otherwise in
// Microsoft Office, otherwise in LibreOffice. Other file types use the system default.
func OpenInLocalEditor(path string) (string, error) {
	if _, err := os.Stat(path); err != nil {
		return "", err
	}
	family := docFamily(path)
	if family == "" {
		if err := OpenPath(path); err != nil {
			return "", err
		}
		return "系统默认应用", nil
	}
	exe, args, label, ok := findEditor(family)
	if !ok {
		if err := OpenPath(path); err != nil {
			return "", err
		}
		return "系统默认应用", nil
	}
	cmd := append(append([]string{}, args...), path)
	if err := startCommand(exe, cmd...); err != nil {
		return "", err
	}
	return label, nil
}
