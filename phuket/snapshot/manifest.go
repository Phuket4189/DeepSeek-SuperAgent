// Package snapshot implements the isolated M3 project handoff. Callers choose
// one directory and one private scope. A manifest never contains an absolute
// path, an executable command, or authority to change the original project.
package snapshot

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	Format            = 1
	BlockSize         = 4 << 20
	MaxBytes    int64 = 4 << 30
	MaxFile     int64 = 2 << 30
	MaxFiles          = 50000
	MaxManifest       = 32 << 20
)

var (
	ErrUnsafe     = errors.New("路径或文件类型不适合跨端还原")
	ErrScope      = errors.New("快照不属于当前任务授权范围")
	ErrIncomplete = errors.New("所需文件或分块尚未全部验证")
	ErrChanged    = errors.New("快照或原目录内容已变化")
	ErrCorrupt    = errors.New("快照元数据或文件校验失败")
	ErrLarge      = errors.New("快照超过当前试验限制")
	digestRE      = regexp.MustCompile(`^[a-f0-9]{64}$`)
	scopeRE       = regexp.MustCompile(`^[a-f0-9]{32}$`)
	gitRE         = regexp.MustCompile(`^(?:[a-f0-9]{40}|[a-f0-9]{64})$`)
	reserved      = regexp.MustCompile(`(?i)^(con|prn|aux|nul|clock\$|conin\$|conout\$|com[0-9¹²³]|lpt[0-9¹²³])(?:\.|$)`)
)

type File struct {
	Path   string   `json:"path"`
	Digest string   `json:"sha256"`
	Size   int64    `json:"size"`
	Exec   bool     `json:"executable,omitempty"`
	Binary bool     `json:"binary,omitempty"`
	Chunks []string `json:"chunks"`
}
type Change struct {
	Path        string `json:"path"`
	Index       string `json:"staged,omitempty"`
	Work        string `json:"working,omitempty"`
	IndexObject string `json:"index_object,omitempty"`
}
type Manifest struct {
	Version int      `json:"version"`
	Scope   string   `json:"scope"`
	Base    string   `json:"base_commit,omitempty"`
	Files   []File   `json:"files"`
	Deleted []string `json:"deleted,omitempty"`
	Changes []Change `json:"changes,omitempty"`
}
type Skipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}
type Capture struct {
	Manifest Manifest `json:"manifest"`
	// Local only. Never serialize this list into the transferable manifest.
	Skipped []Skipped `json:"-"`
}
type Options struct {
	// Only exact relative names in this list may be treated as binary assets.
	Assets   []string
	Required []string
}

func NewScope() string        { return task.ID() }
func hash(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
func encode(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic("unsupported internal snapshot type")
	}
	return data
}
func (m Manifest) ID() string { return hash(encode(m)) }

func portable(p string) bool {
	if p == "" || p == "." || len(p) > 230 || !utf8.ValidString(p) || !filepath.IsLocal(p) || path.Clean(p) != p || strings.ContainsAny(p, `\:*?"<>|`) {
		return false
	}
	if strings.IndexFunc(p, func(c rune) bool { return unicode.IsControl(c) || unicode.In(c, unicode.Cf) }) >= 0 {
		return false
	}
	for _, s := range strings.Split(p, "/") {
		if s == "" || s == "." || s == ".." || len(s) > 200 || strings.HasSuffix(s, " ") || strings.HasSuffix(s, ".") || reserved.MatchString(s) {
			return false
		}
	}
	return true
}
func canonical(p string) string { return cases.Fold().String(norm.NFC.String(p)) }
func exclusion(p string) string {
	if !portable(p) {
		return "不可移植的路径"
	}
	if task.Sensitive(p) {
		return "名称含疑似凭据"
	}
	for _, s := range strings.Split(strings.ToLower(p), "/") {
		switch s {
		case ".git", ".hg", ".svn", ".github", ".gitmodules", ".gitattributes", ".gitconfig", ".git-credentials",
			".ssh", ".aws", ".azure", ".gnupg", ".kube", ".docker", ".npmrc", ".pypirc", ".netrc",
			".phuket-agent", ".phuket-mesh", ".superagent", "profile", "credentials", "secrets", "id_rsa", "id_ed25519",
			"local.properties", "key.properties", "google-services.json", "googleservice-info.plist", "auth.json", "config.local.json",
			"endpoint.json", "membership.json", "public-card.json", "deployment.json", "authorized_keys", "known_hosts":
			return "本地配置、身份或控制文件"
		case "build", "dist", ".cache", ".gradle", "node_modules", "vendor", ".swiftpm", ".idea", ".vscode", "__pycache__",
			".venv", "venv", ".next", "deriveddata", "pods", "coverage", ".ds_store", ".pytest_cache", "target", ".build":
			return "缓存、工具或构建目录"
		}
		if strings.HasPrefix(s, ".env") || strings.HasPrefix(s, ".phuket-") || strings.HasPrefix(s, ".git") && s != ".gitignore" ||
			strings.Contains(s, "password") || strings.Contains(s, "credential") || strings.Contains(s, "secret") ||
			strings.HasPrefix(s, "private_key") || strings.HasPrefix(s, "token.") || strings.HasPrefix(s, ".auth") {
			return "可能含敏感资料"
		}
		switch path.Ext(s) {
		case ".pem", ".key", ".der", ".pfx", ".p12", ".cer", ".jks", ".keystore", ".mobileprovision", ".provisionprofile",
			".db", ".db3", ".sqlite", ".sqlite3", ".sqlite-wal", ".sqlite-shm", ".kdbx", ".log", ".bak", ".local", ".env":
			return "凭据、签名或需专门备份的资料"
		}
	}
	return ""
}

// Validate every prefix. Two inputs with folder names differing only by
// Unicode composition or case would otherwise collapse on some platforms.
func checkNames(paths []string) error {
	claimed := map[string]string{}
	leaves := map[string]bool{}
	for _, name := range paths {
		if exclusion(name) != "" {
			return ErrUnsafe
		}
		for p := name; p != "."; p = path.Dir(p) {
			key := canonical(p)
			old, seen := claimed[key]
			if seen && (old != p || p == name || leaves[key]) {
				return fmt.Errorf("%w，存在重名或目录冲突", ErrUnsafe)
			}
			claimed[key] = p
			if p == name {
				leaves[key] = true
			}
		}
	}
	return nil
}

func (m Manifest) Validate() error {
	if m.Version != Format || !scopeRE.MatchString(m.Scope) || m.Base != "" && !gitRE.MatchString(m.Base) {
		return ErrCorrupt
	}
	if len(m.Files)+len(m.Deleted) > MaxFiles || len(m.Changes) > MaxFiles {
		return ErrLarge
	}
	var total int64
	var last string
	var paths []string
	known := map[string]bool{}
	sizes := map[string]int{}
	for _, f := range m.Files {
		if f.Path <= last || !digestRE.MatchString(f.Digest) || f.Size < 0 || f.Size > MaxFile || !f.Binary && f.Size > BlockSize ||
			int64(len(f.Chunks)) != (f.Size+BlockSize-1)/BlockSize {
			return ErrCorrupt
		}
		if f.Size == 0 && f.Digest != hash(nil) {
			return ErrCorrupt
		}
		total += f.Size
		if total > MaxBytes {
			return ErrLarge
		}
		last = f.Path
		paths = append(paths, f.Path)
		known[f.Path] = true
		for i, h := range f.Chunks {
			size := int(min(int64(BlockSize), f.Size-int64(i)*BlockSize))
			if !digestRE.MatchString(h) || sizes[h] != 0 && sizes[h] != size {
				return ErrCorrupt
			}
			sizes[h] = size
		}
	}
	last = ""
	for _, p := range m.Deleted {
		if p <= last || known[p] {
			return ErrCorrupt
		}
		paths = append(paths, p)
		known[p] = true
		last = p
	}
	if err := checkNames(paths); err != nil {
		return err
	}
	last = ""
	for _, c := range m.Changes {
		if !known[c.Path] || c.Path <= last || c.IndexObject != "" && !gitRE.MatchString(c.IndexObject) ||
			!slices.Contains([]string{"", "added", "modified", "deleted"}, c.Index) ||
			!slices.Contains([]string{"", "added", "modified", "deleted", "untracked"}, c.Work) {
			return ErrCorrupt
		}
		last = c.Path
	}
	if len(encode(m)) > MaxManifest {
		return ErrLarge
	}
	return nil
}

func (m Manifest) File(name string) (File, bool) {
	i, found := slices.BinarySearchFunc(m.Files, name, func(f File, p string) int { return strings.Compare(f.Path, p) })
	if !found {
		return File{}, false
	}
	return m.Files[i], true
}

func (m Manifest) Require(names []string) error {
	for _, p := range names {
		if exclusion(p) != "" {
			return ErrUnsafe
		}
		if _, ok := m.File(p); !ok {
			return fmt.Errorf("%w，必要输入缺失", ErrIncomplete)
		}
	}
	return nil
}
