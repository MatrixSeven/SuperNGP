package worker

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	"super-ngp/internal/protocol"
)

var windowsDrive = regexp.MustCompile(`^[A-Za-z]:/`)
var windowsDevice = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\.|$)`)
var staticIndexName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,127}$`)

// ValidateStaticPath is independent of the Master's OS. An empty targetOS accepts
// either path syntax for previews. Network shares and filesystem roots are not mounts.
func ValidateStaticPath(value, targetOS string) error {
	if value == "" || !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 || strings.ContainsAny(value, `$"{};`) {
		return errors.New("invalid character in static directory path")
	}
	p := strings.ReplaceAll(value, `\`, "/")
	windows := windowsDrive.MatchString(p)
	switch targetOS {
	case "", "linux", "windows":
	default:
		return errors.New("unsupported target operating system")
	}
	if (targetOS == "windows" && !windows) || (targetOS == "linux" && windows) {
		return errors.New("static directory must be an absolute path for the target operating system")
	}
	if windows {
		p = p[2:]
	} else if strings.Contains(value, `\`) {
		return errors.New("backslash is not allowed in a POSIX static directory path")
	}
	if len(p) < 2 || p[0] != '/' || strings.HasPrefix(p, "//") || path.Clean(p) != strings.TrimSuffix(p, "/") {
		return errors.New("provide a clean absolute static directory below a filesystem root")
	}
	for _, part := range strings.Split(strings.Trim(p, "/"), "/") {
		if windows && (strings.ContainsAny(part, `<>:|?*`) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || windowsDevice.MatchString(part)) {
			return errors.New("invalid Windows directory component")
		}
	}
	return nil
}
func indexName(r protocol.Route) string {
	if r.Index == "" {
		return "index.html"
	}
	return r.Index
}

type staticMount struct {
	Directory, RequiredIndex string
	ExactAlias               bool `json:",omitempty"`
	AllowMissingRoot         bool `json:",omitempty"`
}

func staticMounts(s protocol.Snapshot) []staticMount {
	var mounts []staticMount
	for _, site := range s.Sites {
		if !site.Enabled {
			continue
		}
		for _, route := range site.Routes {
			if route.Type != "static" {
				continue
			}
			mount := staticMount{Directory: route.StaticPath}
			if route.SPAFallback {
				mount.RequiredIndex = indexName(route)
			}
			mounts = append(mounts, mount)
		}
	}
	return mounts
}
func within(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}
func (r *Runtime) checkMounts(mounts []staticMount) error {
	if len(mounts) == 0 {
		return nil
	}

	private, err := filepath.EvalSymlinks(filepath.Dir(r.Dir))
	if err != nil {
		return err
	}
	for _, m := range mounts {
		if err := ValidateStaticPath(m.Directory, runtime.GOOS); err != nil {
			return err
		}
		p := filepath.Clean(m.Directory)
		real, err := filepath.EvalSymlinks(p)
		missing := false
		if m.AllowMissingRoot && errors.Is(err, os.ErrNotExist) {
			// Nginx can load a native root before the directory is populated.
			// Resolve its existing parent and reject a broken target symlink.
			if _, pathErr := os.Lstat(p); errors.Is(pathErr, os.ErrNotExist) {
				if parent, parentErr := filepath.EvalSymlinks(filepath.Dir(p)); parentErr == nil {
					real, err, missing = filepath.Join(parent, filepath.Base(p)), nil, true
				}
			}
		}
		if err != nil {
			return fmt.Errorf("static directory %s: %w", p, err)
		}
		if p != real && !(runtime.GOOS == "windows" && strings.EqualFold(p, real)) {
			return fmt.Errorf("use the real directory path instead of the symlink %s", p)
		}
		if r.state.LogsDir != "" && (within(r.state.LogsDir, real) || within(real, r.state.LogsDir)) {
			return errors.New("a static directory cannot contain or be inside the Worker log directory")
		}
		if within(private, real) || within(real, private) {
			return errors.New("a static directory cannot contain or be inside the private Worker data directory")
		}
		if missing {
			continue
		}
		info, err := os.Stat(real)
		if err != nil {
			return fmt.Errorf("stat static path: %w", err)
		}
		if m.ExactAlias && info.Mode().IsRegular() {
			f, err := os.Open(real)
			if err != nil {
				return fmt.Errorf("open static file %s: %w", real, err)
			}
			_ = f.Close()
			continue
		}
		if !info.IsDir() {
			return fmt.Errorf("static path %s is not a directory", real)
		}
		if err := validateStaticTree(real); err != nil {
			return err
		}
		if m.RequiredIndex != "" {
			if !staticIndexName.MatchString(m.RequiredIndex) {
				return errors.New("invalid SPA index filename")
			}
			index := filepath.Join(real, m.RequiredIndex)
			file, e := os.Lstat(index)
			if e != nil {
				return fmt.Errorf("read SPA index %s: %w", index, e)
			}
			if !file.Mode().IsRegular() {
				return fmt.Errorf("SPA index %s must be a regular file", index)
			}
		}
	}
	return nil
}

const staticTypes = `      default_type application/octet-stream;
      types {
        text/html html htm;
        text/css css;
        text/javascript js mjs;
        text/plain txt;
        text/csv csv;
        application/json json map;
        application/xml xml;
        application/manifest+json webmanifest;
        application/wasm wasm;
        application/pdf pdf;
        application/zip zip;
        image/svg+xml svg;
        image/png png;
        image/jpeg jpg jpeg;
        image/gif gif;
        image/x-icon ico;
        image/webp webp;
        image/avif avif;
        font/woff woff;
        font/woff2 woff2;
        font/ttf ttf;
        font/otf otf;
        video/mp4 mp4;
        video/webm webm;
        audio/mpeg mp3;
      }
`

func staticBlock(b *strings.Builder, r protocol.Route, routeIndex int, access *protocol.IPAccess) error {
	if r.Target != "" || r.UpstreamID != "" || r.WebSocket || r.SSE || r.TimeoutSeconds != 0 || r.StripPrefix {
		return errors.New("static routes do not accept proxy fields")
	}
	if !strings.HasSuffix(r.Path, "/") || path.Clean(r.Path) != strings.TrimSuffix(r.Path, "/") && r.Path != "/" || strings.Contains(r.Path, "//") || strings.Contains(r.Path, "%") || strings.Contains(r.Path, "/.") {
		return errors.New("use a clean static directory URL prefix ending in /")
	}
	if err := ValidateStaticPath(r.StaticPath, ""); err != nil {
		return err
	}
	index := indexName(r)
	if !staticIndexName.MatchString(index) {
		return errors.New("index must be a single filename")
	}
	directory := strings.TrimSuffix(strings.ReplaceAll(r.StaticPath, `\`, "/"), "/")
	fmt.Fprintf(b, "    location %s {\n", r.Path)
	writeAccessRules(b, access, "      ")
	if r.Path == "/" {
		fmt.Fprintf(b, "      root \"%s\";\n", directory)
	} else {
		fmt.Fprintf(b, "      alias \"%s/\";\n", directory)
	}
	fmt.Fprintf(b, "      index %s;\n", index)
	b.WriteString("      autoindex off;\n")
	// ValidateStaticPath established that a drive-qualified mount targets Windows.
	symlinks := "      disable_symlinks on;\n"
	if windowsDrive.MatchString(directory) {
		symlinks = ""
	}
	b.WriteString(symlinks)
	b.WriteString(staticTypes)
	// The nested regex applies solely to this static prefix. Exact ACME challenge
	// locations and longer proxy prefixes keep their normal Nginx precedence.
	b.WriteString("      location ~ (?:^|/)[.] { return 404; }\n")
	if r.SPAFallback {
		fmt.Fprintf(b, "      try_files $uri $uri/ @ngp_spa_%d;\n", routeIndex)
	}
	b.WriteString("    }\n")
	if r.SPAFallback {
		// A named location serves the explicit local entrypoint without rematching
		// a neighbouring proxy route. Missing index files fail cleanly with 404.
		fmt.Fprintf(b, "    location @ngp_spa_%d {\n      root \"%s\";\n", routeIndex, directory)
		writeAccessRules(b, access, "      ")
		b.WriteString(symlinks)
		b.WriteString(staticTypes)
		fmt.Fprintf(b, "      try_files /%s =404;\n    }\n", index)
	}
	return nil
}
