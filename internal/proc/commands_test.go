package proc

import (
	"reflect"
	"strings"
	"testing"
)

// Synthetic fixtures only.

const snapWrap = "source /home/u/.claude/shell-snapshots/snapshot-bash-1-abc.sh 2>/dev/null || true && shopt -u extglob && eval 'go test ./...' < /dev/null && pwd -P >| /tmp/claude-1-cwd"

var (
	wrapA   = []string{"/bin/bash", "-c", snapWrap}
	wrapEnv = []string{"/bin/bash", "-c", `\eval "\builtin unset -v __CLAUDE_CC_COMMAND_TEXT; ${__CLAUDE_CC_COMMAND_TEXT?}"`}
)

func TestIsShellWrapper(t *testing.T) {
	for _, c := range []struct {
		argv []string
		want bool
	}{
		{wrapA, true},
		{wrapEnv, true},
		{[]string{"bash", "-c", snapWrap}, true},
		{[]string{"/usr/bin/zsh", "-c", "source /x/shell-snapshots/snapshot-zsh-1.sh && eval 'ls'"}, true},
		{[]string{"/bin/sh", "-c", snapWrap}, true},
		{[]string{"/bin/bash", snapWrap}, false},                                // no -c
		{[]string{"/bin/bash", "-c", "source ~/.bashrc && make"}, false},        // no snapshot path
		{[]string{"/usr/bin/fish", "-c", snapWrap}, false},                      // other shell
		{[]string{"/bin/bash", "-c", "echo /shell-snapshots/snapshot-"}, false}, // not a source line
		{nil, false},
	} {
		if got := IsShellWrapper(c.argv); got != c.want {
			t.Errorf("IsShellWrapper(%q) = %v", c.argv, got)
		}
	}
}

// fakeTable is a process table plus argv per pid.
type fakeTable struct {
	procs []Proc
	argv  map[int][]string
}

func (f *fakeTable) add(pid, ppid int, start uint64, argv ...string) {
	f.addS(pid, ppid, 0, start, argv...)
}

func (f *fakeTable) addS(pid, ppid, sid int, start uint64, argv ...string) {
	f.procs = append(f.procs, Proc{PID: pid, PPID: ppid, Session: sid, Start: start})
	f.argv[pid] = argv
}

func (f *fakeTable) argvOf(p Proc) []string { return f.argv[p.PID] }

func isClaudeFake(p Proc) bool { return p.PID == 900 } // the daemon

func newFake() *fakeTable { return &fakeTable{argv: map[int][]string{}} }

type cmdSummary struct {
	Wrapper, Root, Procs int
	Label                string
	Detached             bool
}

func summarize(f *fakeTable, sc SessionCommands) []cmdSummary {
	var out []cmdSummary
	for _, c := range sc.Commands {
		label := "shell"
		if c.Root.PID != 0 {
			label = CommandLabel(f.argv[c.Root.PID])
		}
		out = append(out, cmdSummary{c.Wrapper, c.Root.PID, c.Procs, label, c.Detached})
	}
	return out
}

func TestCommands(t *testing.T) {
	f := newFake()
	// Session 100: go test with two children; a pipeline; a subshell fork
	// running sleep; a bare wrapper; an MCP server; the daemon.
	f.add(100, 1, 10, "claude")
	f.addS(110, 100, 110, 20, wrapA...)
	f.addS(111, 110, 110, 21, "go", "test", "./...")
	f.addS(112, 111, 110, 22, "/tmp/go-build/x.test")
	f.addS(113, 111, 110, 23, "compile")
	f.addS(120, 100, 120, 30, wrapA...)
	f.addS(121, 120, 120, 31, "go", "vet", "./...")
	f.addS(122, 120, 120, 31, "tail", "-20")
	f.addS(130, 100, 130, 40, wrapEnv...)
	f.addS(131, 130, 130, 41, wrapEnv...) // subshell fork: same argv
	f.addS(132, 131, 130, 42, "sleep", "3")
	f.addS(140, 100, 140, 50, wrapA...)
	f.add(150, 100, 60, "node", "/opt/mcp/server.js")
	f.add(151, 100, 61, "gopls")
	f.add(900, 100, 5, "claude", "daemon", "run")
	// The daemon hosts another session (200) whose wrapper must not count
	// for session 100.
	f.add(901, 900, 6, "claude", "bg-pty-host")
	f.add(200, 901, 7, "claude", "--bg")
	f.addS(210, 200, 210, 70, wrapA...)
	f.addS(211, 210, 210, 71, "npm", "run", "dev")
	// A zombie wrapper child.
	f.procs = append(f.procs, Proc{PID: 160, PPID: 100, Start: 80, Zombie: true})

	tree := NewTree(f.procs)
	res, mem := tree.Commands([]int{100, 200}, f.argvOf, isClaudeFake, nil)
	got := summarize(f, res[100])
	want := []cmdSummary{
		{110, 111, 3, "go test", false},
		{120, 121, 2, "go vet", false},
		{130, 132, 1, "sleep", false},
		{140, 0, 0, "shell", false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("session 100:\n got %+v\nwant %+v", got, want)
	}
	if res[100].Helpers != 2 {
		t.Errorf("helpers = %d, want 2 (MCP server and gopls; not the daemon)", res[100].Helpers)
	}
	if got := summarize(f, res[200]); !reflect.DeepEqual(got, []cmdSummary{{210, 211, 1, "npm run dev", false}}) {
		t.Errorf("session 200: %+v", got)
	}
	if mem[110] != 100 || mem[210] != 200 || len(mem) != 5 {
		t.Errorf("memory = %v", mem)
	}

	// The wrapper of `( server & )` exits: the server keeps its session id
	// and stays on session 100. A subshell fork left in that session isn't
	// shown. Once it exits too, the wrapper is forgotten.
	g := newFake()
	g.add(100, 1, 10, "claude")
	g.addS(171, 1, 170, 90, "python3", "-m", "http.server", "8765")
	g.addS(172, 1, 170, 91, wrapA...)
	res, mem = NewTree(g.procs).Commands([]int{100}, g.argvOf, isClaudeFake, map[int]int{170: 100, 999: 100})
	if got := summarize(g, res[100]); !reflect.DeepEqual(got, []cmdSummary{{170, 171, 1, "http.server", true}}) {
		t.Errorf("detached: %+v", got)
	}
	if !reflect.DeepEqual(mem, map[int]int{170: 100}) {
		t.Errorf("detached memory = %v", mem)
	}
	h := newFake()
	h.add(100, 1, 10, "claude")
	if _, mem = NewTree(h.procs).Commands([]int{100}, h.argvOf, isClaudeFake, mem); len(mem) != 0 {
		t.Errorf("forgotten memory = %v", mem)
	}
}

// TestCommandsDepth: wrappers are searched among the session's direct
// children only (a sandbox launcher in between isn't followed).
func TestCommandsDepth(t *testing.T) {
	f := newFake()
	f.add(100, 1, 10, "claude")
	f.add(101, 100, 11, "bwrap", "--ro-bind", "/", "/")
	f.addS(102, 101, 102, 12, wrapA...)
	f.addS(103, 102, 102, 13, "make")
	res, _ := NewTree(f.procs).Commands([]int{100}, f.argvOf, isClaudeFake, nil)
	if len(res[100].Commands) != 0 || res[100].Helpers != 1 {
		t.Fatalf("got %+v", res[100])
	}
}

func TestCommandLabel(t *testing.T) {
	for _, c := range []struct {
		argv []string
		want string
	}{
		{[]string{"go", "test", "./..."}, "go test"},
		{[]string{"/usr/local/go/bin/go", "build", "-o", "bin/tam"}, "go build"},
		{[]string{"node", "/usr/lib/node_modules/npm/bin/npm-cli.js", "run", "dev"}, "npm run dev"},
		{[]string{"node", "/usr/lib/node_modules/npm/bin/npx-cli.js", "vitest"}, "npx vitest"},
		{[]string{"python3", "-m", "pytest", "-x", "tests/"}, "pytest"},
		{[]string{"python3", "-m", "http.server", "8765"}, "http.server"},
		{[]string{"python3.12", "-u", "manage.py", "runserver"}, "manage runserver"},
		{[]string{"python3", "-c", "print(1)"}, "python3"},
		{[]string{"env", "CGO_ENABLED=0", "make", "build"}, "make build"},
		{[]string{"env", "-u", "TMUX", "-i", "make"}, "make"},
		{[]string{"timeout", "30", "go", "vet", "./..."}, "go vet"},
		{[]string{"timeout", "-s", "KILL", "-k", "5", "30", "go", "vet"}, "go vet"},
		{[]string{"sudo", "-u", "postgres", "psql"}, "psql"},
		{[]string{"nice", "-n", "10", "nohup", "make", "all"}, "make all"},
		{[]string{"stdbuf", "-oL", "tail", "-f", "x.log"}, "tail"},
		{[]string{"curl", "https://u:p@host/x"}, "curl"},
		{[]string{"bash", "scripts/deploy.sh", "prod"}, "deploy prod"},
		{[]string{"bun", "run", "dev"}, "bun run dev"},
		{[]string{"npm", "exec", "eslint", "."}, "npm exec eslint"},
		{[]string{"C:\\Go\\bin\\go.exe", "test"}, "go test"},
		{[]string{"node server --port 3"}, "node server"},              // rewritten title, one element
		{[]string{"vault", "login", "sk-abcdefgh1234"}, "vault login"}, // token never in a label
		{[]string{"echo", "sk-abcdefgh1234"}, "echo"},
		{[]string{"tool", "s3cr3t/x"}, "tool"},
		{[]string{"git", "a-very-long-word-that-exceeds-the-limit"}, "git"},
		{[]string{"env"}, "env"},
		{nil, ""},
	} {
		if got := CommandLabel(c.argv); got != c.want {
			t.Errorf("CommandLabel(%q) = %q, want %q", c.argv, got, c.want)
		}
	}
	if ProgramOnly("npm run dev") != "npm" || ProgramOnly("make") != "make" {
		t.Fatal("ProgramOnly")
	}
}

func TestRedactArgs(t *testing.T) {
	for _, c := range []struct {
		in, want string // space-separated argv; '|' separates elements containing spaces
	}{
		// Kept.
		{"go test ./...", "go test ./..."},
		{"git show 3f9a1c0d2b7e4f5a6b8c9d0e1f2a3b4c5d6e7f80", "git show 3f9a1c0d2b7e4f5a6b8c9d0e1f2a3b4c5d6e7f80"},
		{"ssh --key-file ./k.pem host", "ssh --key-file ./k.pem host"},
		{"ssh --key ./k.pem host", "ssh --key ./k.pem host"},
		{"git log --author=sam", "git log --author=sam"},
		{"sort --sort-key name x", "sort --sort-key name x"},
		{"gh repo create --private myrepo", "gh repo create --private myrepo"},
		{"git clone ssh://git@github.com/o/r", "git clone ssh://git@github.com/o/r"},
		{"docker login --password-stdin", "docker login --password-stdin"},
		{"mkdir -p a/b", "mkdir -p a/b"},
		{"env CGO_ENABLED=0 make", "env CGO_ENABLED=0 make"},
		// Flags.
		{"tool --token abc123", "tool --token ***"},
		{"tool --token=abc123", "tool --token=***"},
		{"tool --password hunter2", "tool --password ***"},
		{"tool --api-key=k1", "tool --api-key=***"},
		{"tool --sort-key=name", "tool --sort-key=***"},
		{"tool --key a+b/c==", "tool --key ***"},
		{"tool --client-secret s", "tool --client-secret ***"},
		// curl.
		{"curl -u user:pw https://x", "curl -u user:*** https://x"},
		{"curl --user user:pw https://x", "curl --user user:*** https://x"},
		{"curl -H Authorization:|Bearer|sk-test123 https://x", "curl -H 'Authorization: ***' https://x"},
		{"curl -H Cookie:|sid=1 https://x", "curl -H 'Cookie: ***' https://x"},
		{"curl -H X-Api-Key:|k https://x", "curl -H 'X-Api-Key: ***' https://x"},
		{"curl -H Accept:|json https://x", "curl -H 'Accept: json' https://x"},
		{"curl https://user:pw@example.invalid/?token=abc&page=2", "curl 'https://user:***@example.invalid/?token=***&page=2'"},
		{"git clone https://abcdef0123456789abcdef@github.com/o/r", "git clone https://***@github.com/o/r"},
		{"curl -d {\"user\":\"a\",\"password\":\"p\"} https://x", "curl -d '{\"user\":\"a\",\"password\":\"***\"}' https://x"},
		{"curl -d user=a&password=b https://x", "curl -d 'user=a&password=***' https://x"},
		// Short password flags.
		{"docker login -u me -p pw registry", "docker login -u me -p *** registry"},
		{"redis-cli -a pw ping", "redis-cli -a *** ping"},
		{"mysql -uroot -psecret db", "mysql -uroot -p*** db"},
		{"sshpass -p pw ssh host", "sshpass -p *** ssh host"},
		// Nested and positional.
		{"kubectl create secret generic x --from-literal=password=pw", "kubectl create secret generic x --from-literal=password=***"},
		{"vault login s.abcdef", "vault login ***"},
		{"openssl passwd -1 pw", "openssl passwd -1 ***"},
		{"aws configure set aws_secret_access_key v", "aws configure set aws_secret_access_key ***"},
		{"env GITHUB_TOKEN=ghx make", "env GITHUB_TOKEN=*** make"},
		// Token shapes anywhere.
		{"echo prefix-ghp_abcdefghijklmnop", "echo prefix-***"},
		{"echo xoxb-1234567-abc", "echo ***"},
		{"echo AKIAABCDEFGHIJKLMNOP", "echo ***"},
		{"echo eyJhbGciOi.eyJzdWIiOi.c2ln", "echo ***"},
		{"echo task-runner", "echo task-runner"},
	} {
		in := splitCase(c.in)
		got := JoinArgs(RedactArgs(in))
		if got != c.want {
			t.Errorf("RedactArgs(%q)\n got %s\nwant %s", c.in, got, c.want)
		}
		for _, a := range in {
			if strings.Contains(a, "|") {
				t.Fatalf("bad case %q", c.in)
			}
		}
	}
}

// splitCase splits on spaces, then turns '|' into a space inside elements.
func splitCase(s string) []string {
	var out []string
	for _, f := range strings.Fields(s) {
		out = append(out, strings.ReplaceAll(f, "|", " "))
	}
	return out
}

func TestJoinArgs(t *testing.T) {
	if got := JoinArgs([]string{"echo", "it's", "a b", ""}); got != `echo 'it'\''s' 'a b' ''` {
		t.Fatal(got)
	}
}
