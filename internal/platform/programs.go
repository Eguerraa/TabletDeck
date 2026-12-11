package platform

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// ExpandPath reads a path the way OpenPath and OpenApp do: "~/" is the home folder, and on
// Windows %VAR% (and $VAR) is an environment variable.
func ExpandPath(p string) string { return expandPathFor(runtime.GOOS, p) }

var percentVar = regexp.MustCompile(`%([A-Za-z0-9_]+)%`)

func expandPathFor(goos, p string) string {
	if strings.HasPrefix(p, "~/") || (goos == "windows" && strings.HasPrefix(p, `~\`)) {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, p[2:])
	}
	if goos == "windows" {
		p = os.ExpandEnv(percentVar.ReplaceAllString(p, "$${$1}"))
	}
	return p
}

// LooksLikeProgramPath reports whether an app name given to OpenApp is a path rather than a
// name: OpenApp then starts that file instead of an installed app. It covers every name the
// Windows OpenApp treats as a path, and the POSIX and HFS paths AppleScript accepts.
func LooksLikeProgramPath(app string) bool {
	l := strings.ToLower(strings.TrimSpace(app))
	return strings.ContainsAny(l, `/\:`) || strings.HasSuffix(l, ".exe") || strings.HasSuffix(l, ".app")
}

// OpensProgram reports whether OpenPath(path) could run code rather than show a document or a
// folder. Without allowShell only folders and known document and media types are opened: any
// program, script, shortcut, installer, alias, app bundle or file type that isn't known is
// refused, since the system opens a file with whatever handler it has registered for its type.
// A path on a network share (\\server\share) and a relative path are refused too. A path that
// doesn't exist is allowed, since OpenPath refuses it anyway.
func OpensProgram(path string) bool {
	p := ExpandPath(path)
	if isNetworkPath(runtime.GOOS, p) || !filepath.IsAbs(p) {
		return true
	}
	p = filepath.Clean(p)
	fi, err := os.Stat(p)
	if err != nil {
		return false
	}
	if opensProgram(runtime.GOOS, p, fi) || isAlias(p) || isBundle(p, fi) {
		return true
	}
	// A link runs whatever it points at.
	if real, err := filepath.EvalSymlinks(p); err == nil && real != p {
		if isNetworkPath(runtime.GOOS, real) {
			return true
		}
		if rfi, err := os.Stat(real); err == nil && (opensProgram(runtime.GOOS, real, rfi) || isAlias(real) || isBundle(real, rfi)) {
			return true
		}
	}
	return false
}

func isNetworkPath(goos, p string) bool {
	return goos == "windows" && (strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`) ||
		strings.HasPrefix(p, `\/`) || strings.HasPrefix(p, `/\`))
}

// isBundle reports whether a folder is a Mac bundle (an app, installer, plug-in and so on),
// which opens by running it.
func isBundle(p string, fi fs.FileInfo) bool {
	if runtime.GOOS != "darwin" || !fi.IsDir() {
		return false
	}
	_, err := os.Stat(filepath.Join(p, "Contents", "Info.plist"))
	return err == nil
}

// Document and media types that open in a viewer or editor, not as a program.
var documentExts = map[string]bool{
	"txt": true, "text": true, "md": true, "markdown": true, "rtf": true, "pdf": true, "csv": true,
	"tsv": true, "log": true, "json": true, "yaml": true, "yml": true, "toml": true,
	"ini": true, "conf": true, "htm": true, "html": true,
	"doc": true, "docx": true, "xls": true, "xlsx": true, "ppt": true, "pptx": true, "odt": true,
	"ods": true, "odp": true, "odg": true, "dotx": true, "xltx": true, "potx": true, "vsdx": true,
	"pages": true, "numbers": true, "key": true, "epub": true, "ai": true, "dwg": true, "stl": true,
	"png": true, "jpg": true, "jpeg": true, "gif": true, "bmp": true, "tif": true, "tiff": true,
	"webp": true, "avif": true, "heic": true, "heif": true, "svg": true, "ico": true, "psd": true, "raw": true,
	"cr2": true, "nef": true, "dng": true,
	"mp3": true, "m4a": true, "aac": true, "wav": true, "flac": true, "ogg": true, "opus": true,
	"aif": true, "aiff": true, "mp4": true, "m4v": true, "mov": true, "mkv": true, "avi": true,
	"webm": true, "wmv": true, "mpg": true, "mpeg": true,
	"zip": true, "7z": true, "rar": true, "tar": true, "gz": true, "tgz": true, "dmg": true,
}

func opensProgram(goos, p string, fi fs.FileInfo) bool {
	if isNetworkPath(goos, p) {
		return true
	}
	name := p
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	if goos == "windows" {
		// Windows ignores trailing dots and spaces ("x.exe." is x.exe), and "name:stream"
		// opens an alternate data stream.
		name = strings.TrimRight(name, ". ")
		if strings.Contains(name, ":") || strings.Contains(name, "{") {
			return true
		}
	}
	name = strings.ToLower(name)
	ext := ""
	if i := strings.LastIndex(name, "."); i > 0 {
		ext = name[i+1:]
	}
	if fi.IsDir() {
		// Explorer shows a folder whatever its name; on a Mac a folder with an extension can
		// be a bundle that runs (isBundle checks for one without an extension list).
		return goos == "darwin" && ext != "" && macBundleExts[ext]
	}
	if ext == "" {
		// Windows asks which app to use; macOS runs an executable file in Terminal.
		return goos == "darwin" && fi.Mode()&0o111 != 0
	}
	return !documentExts[ext]
}

// Folder types macOS runs or installs when opened, in case one lacks Contents/Info.plist.
var macBundleExts = map[string]bool{
	"app": true, "workflow": true, "action": true, "prefpane": true, "saver": true, "appex": true,
	"plugin": true, "bundle": true, "osax": true, "kext": true, "mpkg": true, "pkg": true,
	"scptd": true, "qlgenerator": true, "mdimporter": true, "xpc": true, "framework": true,
}
