package proc

import (
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// Proc is one row of the process table.
type Proc struct {
	PID, PPID int
	// Session is the session id (Linux stat field 6) or, on macOS, the
	// process group. Claude Code's Bash wrappers lead their own session, so
	// a process that outlives its wrapper keeps the wrapper's pid here.
	Session int
	// Start orders processes by start time: clock ticks since boot on
	// Linux, microseconds since the epoch on macOS. Compare values from one
	// table only; it's never converted to wall-clock time.
	Start uint64
	// Elapsed is how long the process had run when the table was read.
	Elapsed time.Duration
	Zombie  bool
}

// before orders by (Start, PID).
func before(a, b Proc) bool {
	if a.Start != b.Start {
		return a.Start < b.Start
	}
	return a.PID < b.PID
}

// IsShellWrapper reports whether argv is Claude Code's Bash-tool wrapper,
// in either observed form (Claude Code 2.1.353):
//
//	bash -c 'source …/shell-snapshots/snapshot-bash-….sh 2>/dev/null || true && … eval '<cmd>' …'
//	bash -c '\eval "\builtin unset -v __CLAUDE_CC_COMMAND_TEXT; ${__CLAUDE_CC_COMMAND_TEXT?}"'
//
// The second form keeps the command in the wrapper's environment, which tam
// never reads.
func IsShellWrapper(argv []string) bool {
	if len(argv) < 3 || argv[1] != "-c" {
		return false
	}
	switch filepath.Base(strings.ReplaceAll(argv[0], `\`, "/")) {
	case "bash", "zsh", "sh":
	default:
		return false
	}
	s := argv[2]
	return (strings.HasPrefix(s, "source ") && strings.Contains(s, "/shell-snapshots/snapshot-")) ||
		strings.Contains(s, "__CLAUDE_CC_COMMAND_TEXT")
}

// Tree indexes a process table by parent and by session.
type Tree struct {
	byPID     map[int]Proc
	kids      map[int][]Proc
	bySession map[int][]Proc
}

// NewTree builds the indexes; children are ordered by (Start, PID).
func NewTree(ps []Proc) *Tree {
	t := &Tree{byPID: make(map[int]Proc, len(ps)), kids: map[int][]Proc{}, bySession: map[int][]Proc{}}
	for _, p := range ps {
		t.byPID[p.PID] = p
		t.kids[p.PPID] = append(t.kids[p.PPID], p)
		if p.Session > 0 {
			t.bySession[p.Session] = append(t.bySession[p.Session], p)
		}
	}
	for _, m := range []map[int][]Proc{t.kids, t.bySession} {
		for k := range m {
			ps := m[k]
			sort.Slice(ps, func(i, j int) bool { return before(ps[i], ps[j]) })
		}
	}
	return t
}

// Found is one command: everything one Bash wrapper is running.
type Found struct {
	Wrapper int
	// Root is the wrapper's first real descendant by (Start, PID); zero
	// when the wrapper runs only shell builtins right now.
	Root Proc
	// Procs counts real processes: the root, other pipeline stages and
	// their children. Subshell forks of the wrapper aren't counted.
	Procs int
	// Detached: the wrapper exited and these processes outlived it.
	Detached bool
}

// SessionCommands is what one session process is running.
type SessionCommands struct {
	Commands []Found
	// Helpers counts the session's other direct children (MCP servers,
	// language servers, hooks): not Bash wrappers and not Claude Code.
	Helpers int
}

// Limits on one wrapper's subtree walk.
const (
	maxTreeDepth = 16
	maxTreeProcs = 512
)

// Commands finds the commands each session pid is running. Only processes
// under a Bash wrapper count, which excludes Claude's own machinery without
// naming it. Wrappers are searched among a session's direct children.
// remembered maps wrapper pids seen alive in earlier scans to their session
// pid: processes that outlived their wrapper (`cmd &`) still carry its pid
// as their session and stay attributed. The returned map is the memory for
// the next scan. argv returns a process's argv (nil when unreadable);
// isClaude reports Claude Code's own processes.
func (t *Tree) Commands(sessions []int, argv func(Proc) []string, isClaude func(Proc) bool, remembered map[int]int) (map[int]SessionCommands, map[int]int) {
	isSession := make(map[int]bool, len(sessions))
	for _, s := range sessions {
		isSession[s] = true
	}
	res := make(map[int]SessionCommands, len(sessions))
	mem := map[int]int{}
	claimed := map[int]bool{}
	for _, sp := range sessions {
		if _, dup := res[sp]; dup {
			continue
		}
		var sc SessionCommands
		for _, c := range t.kids[sp] {
			if c.Zombie || isSession[c.PID] {
				continue
			}
			a := argv(c)
			if IsShellWrapper(a) {
				sc.Commands = append(sc.Commands, t.collect(c, a, argv, claimed))
				mem[c.PID] = sp
				continue
			}
			if a == nil || isClaude(c) {
				continue
			}
			sc.Helpers++
		}
		res[sp] = sc
	}
	// Processes whose wrapper exited.
	for w, sp := range remembered {
		if _, alive := mem[w]; alive || !isSession[sp] {
			continue
		}
		var real []Proc
		for _, p := range t.bySession[w] {
			if p.Zombie || claimed[p.PID] || p.PID == w || IsShellWrapper(argv(p)) {
				continue
			}
			claimed[p.PID] = true
			real = append(real, p)
		}
		if len(real) == 0 {
			continue
		}
		mem[w] = sp
		sc := res[sp]
		sc.Commands = append(sc.Commands, Found{Wrapper: w, Root: real[0], Procs: len(real), Detached: true})
		res[sp] = sc
	}
	for sp, sc := range res {
		sort.SliceStable(sc.Commands, func(i, j int) bool {
			a, b := sc.Commands[i], sc.Commands[j]
			if a.Root.PID == 0 || b.Root.PID == 0 {
				if (a.Root.PID == 0) != (b.Root.PID == 0) {
					return b.Root.PID == 0
				}
				return a.Wrapper < b.Wrapper
			}
			return before(a.Root, b.Root)
		})
		res[sp] = sc
	}
	return res, mem
}

// collect walks one wrapper's subtree and its session members. A process
// with the wrapper's own argv (a subshell fork: `( … )`, `$( … )`, a loop in
// a pipeline) or another wrapper's form is descended into, never counted.
func (t *Tree) collect(w Proc, wargv []string, argv func(Proc) []string, claimed map[int]bool) Found {
	f := Found{Wrapper: w.PID}
	var real []Proc
	type item struct {
		p     Proc
		depth int
	}
	queue := []item{}
	for _, c := range t.kids[w.PID] {
		queue = append(queue, item{c, 1})
	}
	seen := map[int]bool{w.PID: true}
	visit := func(p Proc) {
		claimed[p.PID] = true
		if a := argv(p); slices.Equal(a, wargv) || IsShellWrapper(a) {
			return
		}
		real = append(real, p)
	}
	for len(queue) > 0 && len(seen) < maxTreeProcs {
		it := queue[0]
		queue = queue[1:]
		if seen[it.p.PID] || it.p.Zombie {
			continue
		}
		seen[it.p.PID] = true
		visit(it.p)
		if it.depth < maxTreeDepth {
			for _, c := range t.kids[it.p.PID] {
				queue = append(queue, item{c, it.depth + 1})
			}
		}
	}
	// Reparented processes still in the wrapper's session (`( cmd & )`).
	for _, p := range t.bySession[w.PID] {
		if !seen[p.PID] && !p.Zombie && !claimed[p.PID] && len(seen) < maxTreeProcs {
			seen[p.PID] = true
			visit(p)
		}
	}
	if len(real) > 0 {
		sort.Slice(real, func(i, j int) bool { return before(real[i], real[j]) })
		f.Root, f.Procs = real[0], len(real)
	}
	return f
}

// --- labels ---

var wordRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._:-]{0,23}$`)

func isWord(s string) bool { return wordRe.MatchString(s) && !tokenRe.MatchString(s) }

// splitTitle splits a rewritten process title ("node server --port 3") that
// arrives as one argv element.
func splitTitle(argv []string) []string {
	if len(argv) == 1 && strings.ContainsAny(argv[0], " \t") {
		return strings.Fields(argv[0])
	}
	return argv
}

// progName is argv[0]'s base name without .exe.
func progName(a string) string {
	b := filepath.Base(strings.ReplaceAll(a, `\`, "/"))
	if strings.HasSuffix(strings.ToLower(b), ".exe") {
		b = b[:len(b)-4]
	}
	return b
}

// Leading wrappers and their options that take a value.
var leaders = map[string]string{
	"env":     "uCS",
	"sudo":    "ugphCDrtUTR",
	"doas":    "uC",
	"nice":    "n",
	"ionice":  "cnp",
	"nohup":   "",
	"time":    "fo",
	"stdbuf":  "ioe",
	"timeout": "sk",
	"command": "",
	"exec":    "a",
}

var longValueOpts = map[string]bool{
	"--unset": true, "--chdir": true, "--split-string": true, "--user": true, "--group": true,
	"--adjustment": true, "--signal": true, "--kill-after": true, "--format": true, "--output": true,
	"--input": true, "--error": true, "--prompt": true, "--host": true,
}

// skipLeader skips one leading wrapper (env, sudo, nice, nohup, time,
// stdbuf, timeout) with its options; ok is false when args[i] isn't one.
func skipLeader(args []string, i int) (int, bool) {
	prog := progName(args[i])
	vopts, ok := leaders[prog]
	if !ok {
		return i, false
	}
	i++
	for i < len(args) {
		a := args[i]
		switch {
		case a == "--":
			i++
			goto operands
		case strings.HasPrefix(a, "--"):
			i++
			if !strings.Contains(a, "=") && longValueOpts[a] {
				i++
			}
		case strings.HasPrefix(a, "-") && len(a) > 1:
			i++
			if len(a) == 2 && strings.ContainsRune(vopts, rune(a[1])) {
				i++
			}
		default:
			goto operands
		}
	}
operands:
	switch prog {
	case "env":
		for i < len(args) && strings.Contains(args[i], "=") && !strings.HasPrefix(args[i], "=") {
			i++
		}
	case "timeout":
		if i < len(args) {
			i++ // the duration
		}
	}
	return i, true
}

var pythonRe = regexp.MustCompile(`^python([0-9]+(\.[0-9]+)?)?w?$`)

func isInterpreter(p string) bool {
	switch p {
	case "node", "bun", "deno", "ruby", "perl", "php", "bash", "sh", "zsh", "dash", "tsx", "ts-node":
		return true
	}
	return pythonRe.MatchString(p)
}

var scriptExt = regexp.MustCompile(`\.(js|mjs|cjs|ts|mts|cts|py|rb|pl|php|sh|bash|zsh)$`)

func looksLikeScript(a string) bool {
	return strings.ContainsAny(a, `/\`) || scriptExt.MatchString(a)
}

// scriptName is a script's base name without extension, with npm's and
// npx's entry points mapped to their commands.
func scriptName(a string) string {
	b := filepath.Base(strings.ReplaceAll(a, `\`, "/"))
	if i := strings.LastIndexByte(b, '.'); i > 0 {
		b = b[:i]
	}
	switch b {
	case "npm-cli":
		return "npm"
	case "npx-cli":
		return "npx"
	}
	return b
}

// CommandLabel is the short label for argv: the program (after leading
// wrappers like env, sudo or timeout, and through interpreters to their
// script or module), then the first following argument when it's word-like,
// and one more after `run` or `exec`. Elements should be sanitized first.
//
//	go test ./...                 → go test
//	node …/npm-cli.js run dev     → npm run dev
//	python3 -m pytest -x tests/   → pytest
//	env CGO_ENABLED=0 make build  → make build
func CommandLabel(argv []string) string {
	args := splitTitle(argv)
	i := 0
	for i < len(args) {
		n, ok := skipLeader(args, i)
		if !ok {
			break
		}
		i = n
	}
	if i >= len(args) {
		if len(args) == 0 {
			return ""
		}
		return progName(args[0])
	}
	prog := progName(args[i])
	i++
	if isInterpreter(prog) {
	opts:
		for i < len(args) && strings.HasPrefix(args[i], "-") && len(args[i]) > 1 {
			switch a := args[i]; {
			case a == "-m" && pythonRe.MatchString(prog):
				if i+1 < len(args) && isWord(args[i+1]) {
					prog = args[i+1]
					i += 2
				}
				break opts
			case a == "-c" || a == "-e" || a == "--eval" || a == "-p" || a == "--print":
				return prog // inline code
			case a == "-r" || a == "--require" || a == "--import" || a == "--loader" || a == "-W" || a == "-X" || a == "-I":
				i += 2
			default:
				i++
			}
		}
		if i < len(args) && looksLikeScript(args[i]) {
			prog = scriptName(args[i])
			i++
		}
	}
	label := prog
	if i < len(args) && isWord(args[i]) {
		label += " " + args[i]
		if (args[i] == "run" || args[i] == "exec") && i+1 < len(args) && isWord(args[i+1]) {
			label += " " + args[i+1]
		}
	}
	return label
}

// ProgramOnly is a label cut to its program name.
func ProgramOnly(label string) string {
	p, _, _ := strings.Cut(label, " ")
	return p
}

// --- redaction ---

// Known token shapes, matched anywhere in an argument.
var tokenRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9])(sk-[A-Za-z0-9_-]{6,}|gh[pousr]_[A-Za-z0-9]{8,}|github_pat_[A-Za-z0-9_]{8,}|glpat-[A-Za-z0-9_-]{8,}|xox[abpr]-[A-Za-z0-9-]{6,}|AKIA[0-9A-Z]{12,}|eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]*)`)

var (
	strongStems = []string{"password", "passwd", "passphrase", "secret", "token", "apikey", "credential",
		"cookie", "bearer", "privatekey", "accesskey", "authorization", "sessionkey", "signingkey"}
	strongSegs = map[string]bool{"pass": true, "pw": true, "pwd": true, "pat": true}
	weakSegs   = map[string]bool{"key": true, "auth": true, "private": true, "cred": true, "creds": true}
	// A name ending in one of these refers to where a secret is, not to the
	// secret (--password-file, --key-path, --token-stdin, --cookie-jar).
	notSecretSuffix = map[string]bool{"file": true, "files": true, "path": true, "dir": true, "name": true,
		"names": true, "id": true, "ids": true, "type": true, "size": true, "length": true, "len": true,
		"stdin": true, "env": true, "var": true, "jar": true, "store": true, "helper": true, "cmd": true,
		"command": true, "prompt": true, "url": true, "algorithm": true, "format": true}
	segSplit = regexp.MustCompile(`[-_.\s]+`)
)

// secretName classifies an option, variable or field name: strong names
// (password, token, secret, …) always hide their value; weak ones (key,
// auth, private, cred) only when the value is attached with = or isn't
// word-like, so `--sort-key name` and `--private repo` stay readable.
func secretName(name string) (strong, weak bool) {
	n := strings.ToLower(strings.TrimLeft(name, "-"))
	segs := segSplit.Split(n, -1)
	if len(segs) == 0 || notSecretSuffix[segs[len(segs)-1]] {
		return false, false
	}
	joined := strings.Join(segs, "")
	for _, s := range strongStems {
		if strings.Contains(joined, s) {
			return true, false
		}
	}
	for _, s := range segs {
		if strongSegs[s] {
			return true, false
		}
		if weakSegs[s] {
			weak = true
		}
	}
	return false, weak
}

func isSecretName(name string) bool { s, w := secretName(name); return s || w }

func pathLike(v string) bool {
	return strings.HasPrefix(v, "/") || strings.HasPrefix(v, "./") || strings.HasPrefix(v, "../") || strings.HasPrefix(v, "~/")
}

const redacted = "***"

var (
	userinfoRe   = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)([^/@\s:]*):([^/@\s]*)@`)
	userTokenRe  = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)([^/@\s:]{16,})@`)
	queryRe      = regexp.MustCompile(`([?&;])([^=&#\s?;]+)=([^&#\s;]*)`)
	jsonPairRe   = regexp.MustCompile(`"([^"\\]{1,64})"(\s*:\s*)"((?:[^"\\]|\\.)*)"`)
	nestedPairRe = regexp.MustCompile(`(^|[\s&;,=(:'"])([A-Za-z_][A-Za-z0-9_.-]{0,63})=([^\s&;,'"]*)`)
	headerNames  = map[string]bool{"authorization": true, "proxy-authorization": true, "cookie": true, "set-cookie": true}
	mysqlFamily  = map[string]bool{"mysql": true, "mariadb": true, "mysqldump": true, "mysqladmin": true, "mysqlimport": true, "mysqlshow": true}
	loginCLIs    = map[string]bool{"docker": true, "podman": true, "helm": true, "oras": true, "buildah": true, "skopeo": true, "nerdctl": true}
)

// redactInside hides secrets inside one argument: known token shapes, URL
// passwords and token userinfo, secret query parameters, JSON fields and
// NAME=value pairs (env assignments, form bodies, --from-literal values,
// inline scripts).
func redactInside(a string) string {
	a = tokenRe.ReplaceAllStringFunc(a, func(m string) string {
		if len(m) > 0 && !isTokenStart(m[0]) {
			return m[:1] + redacted
		}
		return redacted
	})
	a = userinfoRe.ReplaceAllString(a, "${1}${2}:"+redacted+"@")
	a = userTokenRe.ReplaceAllString(a, "${1}"+redacted+"@")
	a = queryRe.ReplaceAllStringFunc(a, func(m string) string {
		sm := queryRe.FindStringSubmatch(m)
		if isSecretName(sm[2]) && sm[3] != "" {
			return sm[1] + sm[2] + "=" + redacted
		}
		return m
	})
	a = jsonPairRe.ReplaceAllStringFunc(a, func(m string) string {
		sm := jsonPairRe.FindStringSubmatch(m)
		if isSecretName(sm[1]) && sm[3] != "" {
			return `"` + sm[1] + `"` + sm[2] + `"` + redacted + `"`
		}
		return m
	})
	a = nestedPairRe.ReplaceAllStringFunc(a, func(m string) string {
		sm := nestedPairRe.FindStringSubmatch(m)
		if isSecretName(sm[2]) && sm[3] != "" && sm[3] != redacted {
			return sm[1] + sm[2] + "=" + redacted
		}
		return m
	})
	return a
}

func isTokenStart(c byte) bool {
	return c == 's' || c == 'g' || c == 'x' || c == 'A' || c == 'e'
}

// redactHeader hides the value of an Authorization-like header ("Name: v").
func redactHeader(h string) string {
	name, _, ok := strings.Cut(h, ":")
	if !ok {
		return h
	}
	if n := strings.TrimSpace(name); headerNames[strings.ToLower(n)] || isSecretName(n) {
		return name + ": " + redacted
	}
	return h
}

// RedactArgs returns a copy of argv with likely secrets replaced by ***.
// It is best effort: see the README's data note for what it misses.
func RedactArgs(argv []string) []string {
	args := slices.Clone(splitTitle(argv))
	i := 0
	for i < len(args) {
		n, ok := skipLeader(args, i)
		if !ok {
			break
		}
		i = n
	}
	prog := ""
	if i < len(args) {
		prog = progName(args[i])
	}
	sub := ""
	if i+1 < len(args) {
		sub = args[i+1]
	}
	hide := make([]bool, len(args))
	for j := 0; j < len(args); j++ {
		a := args[j]
		next := j+1 < len(args)
		switch {
		case a == "-H" || a == "--header":
			if next {
				args[j+1] = redactHeader(args[j+1])
				j++
			}
			continue
		case strings.HasPrefix(a, "--header="):
			args[j] = "--header=" + redactHeader(a[len("--header="):])
			continue
		case strings.HasPrefix(a, "-H") && len(a) > 2:
			args[j] = "-H" + redactHeader(a[2:])
			continue
		case (a == "-u" && (prog == "curl" || prog == "wget")) || a == "--user":
			if next && strings.Contains(args[j+1], ":") {
				u, _, _ := strings.Cut(args[j+1], ":")
				args[j+1] = u + ":" + redacted
				j++
			}
			continue
		case strings.HasPrefix(a, "--user=") && strings.Contains(a[7:], ":"):
			u, _, _ := strings.Cut(a[7:], ":")
			args[j] = "--user=" + u + ":" + redacted
			continue
		case mysqlFamily[prog] && strings.HasPrefix(a, "-p") && len(a) > 2:
			args[j] = "-p" + redacted
			continue
		case a == "-p" && (prog == "sshpass" || (loginCLIs[prog] && sub == "login")),
			a == "-a" && prog == "redis-cli":
			if next {
				hide[j+1] = true
				j++
			}
			continue
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			name, val, hasEq := strings.Cut(a, "=")
			strong, weak := secretName(name)
			if hasEq {
				if (strong || weak) && val != "" && !pathLike(val) {
					args[j] = name + "=" + redacted
				}
				continue
			}
			if next && !strings.HasPrefix(args[j+1], "-") && !pathLike(args[j+1]) &&
				(strong || (weak && !wordRe.MatchString(args[j+1]))) {
				hide[j+1] = true
				j++
			}
			continue
		}
	}
	// Positional secrets.
	positionals := func(from int) {
		for k := from; k < len(args); k++ {
			if !strings.HasPrefix(args[k], "-") && !strings.Contains(args[k], "=") {
				hide[k] = true
			}
		}
	}
	switch {
	case prog == "vault" && sub == "login":
		positionals(i + 2)
	case prog == "openssl" && sub == "passwd":
		positionals(i + 2)
	case prog == "aws" && sub == "configure" && i+4 < len(args) && args[i+2] == "set" && isSecretName(args[i+3]):
		hide[i+4] = true
	}
	for j, a := range args {
		if hide[j] {
			args[j] = redacted
			continue
		}
		args[j] = redactInside(a)
	}
	return args
}

// JoinArgs joins argv for display: single spaces, and single quotes around
// an argument that is empty or contains whitespace, a quote or a shell
// operator.
func JoinArgs(argv []string) string {
	var b strings.Builder
	for i, a := range argv {
		if i > 0 {
			b.WriteByte(' ')
		}
		if a == "" || strings.ContainsAny(a, " \t'\"&|;<>()$`\\") {
			b.WriteString("'" + strings.ReplaceAll(a, "'", `'\''`) + "'")
		} else {
			b.WriteString(a)
		}
	}
	return b.String()
}
