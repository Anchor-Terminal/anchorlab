package pen

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// ServeOptions are where a pen works. In the systemd unit they're all empty.
type ServeOptions struct {
	Root    string // the folder everything is made in: /tmp/pen when empty
	Names   string // the address its name server takes, for a test
	NamesFd int    // or the port itself, already taken (Main)
	Etc     string // where resolv.conf and its like are written: /etc, which in a pen is its own and empty
}

// served is a pen at work.
type served struct {
	o     ServeOptions
	wmu   sync.Mutex
	w     io.Writer
	dns   *names
	root  string // app, home and tmp are in it
	pack  packBody
	cmds  []command
	git   bool
	run   *running
	total int // starts so far
}

const maxStarts = 40

// Serve runs one server for the harness, until the connection ends.
func Serve(conn io.ReadWriter, o ServeOptions) error {
	if o.Root == "" {
		o.Root = "/tmp/pen"
	}
	s := &served{o: o, w: conn, root: o.Root}
	if err := os.MkdirAll(filepath.Join(s.root, "app"), 0o755); err != nil {
		return s.send("packed", false, err.Error(), nil)
	}
	if o.NamesFd > 0 {
		f := os.NewFile(uintptr(o.NamesFd), "names")
		if c, err := net.FilePacketConn(f); err == nil {
			s.dns = answerNames(c)
		}
		f.Close()
	} else if o.Names != "" {
		if c, err := net.ListenPacket("udp", o.Names); err == nil {
			s.dns = answerNames(c)
		}
	}
	s.etc()
	s.git = exec.Command("git", "--version").Run() == nil
	r := bufio.NewReaderSize(conn, 256<<10)
	defer s.stop()
	for {
		m, err := readWire(r)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		switch m.Op {
		case "versions":
			err = s.send("versions", true, "", s.versions())
		case "pack":
			err = s.unpack(m.Body, r)
		case "start":
			var st Start
			if json.Unmarshal(m.Body, &st) != nil {
				return errors.New("a start that isn't one")
			}
			if serr := s.start(st); serr != nil {
				err = s.send("started", false, serr.Error(), nil)
			} else {
				err = s.send("started", true, "", nil)
				s.run.begin()
			}
		case "in":
			if s.run != nil {
				s.run.write(m.Line)
			}
		case "look":
			err = s.send("seen", true, "", s.seen())
		case "stop":
			s.stop()
			err = s.send("stopped", true, "", nil)
		default:
			return fmt.Errorf("an op there isn't: %.20q", m.Op)
		}
		if err != nil {
			return err
		}
	}
}

func (s *served) send(op string, ok bool, why string, body any) error {
	m := wire{Op: op, OK: ok, Error: why}
	if body != nil {
		m.Body, _ = json.Marshal(body)
	}
	return s.write(m)
}

func (s *served) write(m wire) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err = s.w.Write(append(b, '\n'))
	return err
}

// etc gives the pen's own /etc what a program looks up there: who it runs as, and the name server. In
// a test there's nowhere to write it, and nothing is lost but the names.
func (s *served) etc() {
	dir := s.o.Etc
	if dir == "" {
		dir = "/etc"
		if _, err := os.Stat("/etc/passwd"); err == nil {
			return // a machine's own /etc, so this isn't a pen
		}
	}
	id := strconv.Itoa(os.Getuid())
	gid := strconv.Itoa(os.Getgid())
	for name, text := range map[string]string{
		"passwd":        "root:x:0:0:root:/root:/usr/sbin/nologin\nlab:x:" + id + ":" + gid + ":lab:" + filepath.Join(s.root, "home") + ":/bin/sh\n",
		"group":         "root:x:0:\nlab:x:" + gid + ":\n",
		"hosts":         "127.0.0.1 localhost\n::1 localhost\n",
		"resolv.conf":   "nameserver 127.0.0.1\noptions timeout:1 attempts:1\n",
		"nsswitch.conf": "passwd: files\ngroup: files\nhosts: files dns\n",
		"hostname":      "pen\n",
		"machine-id":    strings.Repeat("0", 32) + "\n",
	} {
		os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644)
	}
}

func (s *served) versions() Versions {
	v := Versions{Arch: runtime.GOARCH, Git: s.git}
	if b, err := exec.Command("python3", "-c", "import platform; print(platform.python_version())").Output(); err == nil {
		v.Python = strings.TrimSpace(string(b))
	}
	if b, err := exec.Command("getconf", "GNU_LIBC_VERSION").Output(); err == nil {
		v.Glibc = strings.TrimPrefix(strings.TrimSpace(string(b)), "glibc ")
	}
	return v
}

func (s *served) unpack(body json.RawMessage, r io.Reader) error {
	began := time.Now()
	if json.Unmarshal(body, &s.pack) != nil || len(s.pack.Files) == 0 || len(s.pack.Files) > maxArchives || s.pack.Runtime != "node" && s.pack.Runtime != "python" {
		return errors.New("a pack that isn't one")
	}
	app := filepath.Join(s.root, "app")
	u := &unpacker{root: app}
	var bad error
	for _, a := range s.pack.Files {
		if a.Size < 0 {
			return errors.New("an archive of less than nothing")
		}
		if bad != nil { // its bytes are on the way all the same
			if _, err := io.CopyN(io.Discard, r, a.Size); err != nil {
				return err
			}
			continue
		}
		if err := u.archive(a, r); err != nil {
			bad = fmt.Errorf("%s: %w", a.Path, err)
		}
	}
	if bad != nil {
		return s.send("packed", false, bad.Error(), nil)
	}
	if s.pack.Runtime == "node" {
		linkCommands(app)
		s.cmds = npmCommands(app, s.pack.Name)
	} else {
		s.cmds = pythonCommands(app, s.pack.Name)
	}
	p := Packed{Files: u.files, Bytes: u.bytes, Readme: readme(app, s.pack.Runtime, s.pack.Name), Ms: int(time.Since(began).Milliseconds())}
	for _, c := range s.cmds {
		if len(p.Commands) < 50 {
			p.Commands = append(p.Commands, c.name)
		}
	}
	return s.send("packed", true, "", p)
}

// choose is the command a start means: the one it names, or what npx or uvx would start.
func (s *served) choose(name string) (command, error) {
	if name != "" {
		for _, c := range s.cmds {
			if c.name == name {
				return c, nil
			}
		}
		return command{}, fmt.Errorf("the package has no command %.60q", name)
	}
	if len(s.cmds) == 0 {
		return command{}, errors.New("the package has no command")
	}
	for _, c := range s.cmds {
		if s.pack.Bin != "" && c.file == filepath.FromSlash(s.pack.Bin) {
			return c, nil
		}
	}
	short := strings.ToLower(distSeps.ReplaceAllString(s.pack.Name[strings.LastIndex(s.pack.Name, "/")+1:], "-"))
	for _, c := range s.cmds {
		if strings.ToLower(distSeps.ReplaceAllString(c.name, "-")) == short {
			return c, nil
		}
	}
	for _, c := range s.cmds {
		if strings.Contains(c.name, "mcp") {
			return c, nil
		}
	}
	return s.cmds[0], nil
}

// argv is how the command is started, as its installer would have set it up.
func (s *served) argv(c command) []string {
	app := filepath.Join(s.root, "app")
	if s.pack.Runtime == "python" {
		mod, fn, _ := strings.Cut(c.call, ":")
		first, _, _ := strings.Cut(fn, ".")
		// what pip writes as the command, but for the file it would be in
		return []string{"python3", "-c", fmt.Sprintf("import sys\nsys.argv[0] = %q\nfrom %s import %s\nsys.exit(%s())", c.name, mod, first, fn)}
	}
	file := filepath.Join(app, c.file)
	node := filepath.Join(app, "node", "bin", "node")
	head := make([]byte, 128)
	if f, err := os.Open(file); err == nil {
		n, _ := io.ReadFull(f, head)
		head = head[:n]
		f.Close()
	}
	line, _, _ := bytes.Cut(head, []byte("\n"))
	if bytes.HasPrefix(head, []byte("#!")) && !bytes.Contains(line, []byte("node")) || bytes.HasPrefix(head, []byte("\x7fELF")) {
		return []string{file}
	}
	out := []string{node}
	if i := bytes.Index(line, []byte("node ")); i >= 0 && bytes.HasPrefix(line, []byte("#!")) { // #!/usr/bin/env -S node --flag
		for _, f := range strings.Fields(string(line[i+5:])) {
			if strings.HasPrefix(f, "--") {
				out = append(out, f)
			}
		}
	}
	return append(out, file)
}

func (s *served) start(st Start) error {
	s.stop()
	if s.total++; s.total > maxStarts {
		return errors.New("started too often")
	}
	c, err := s.choose(st.Command)
	if err != nil {
		return err
	}
	home, app := filepath.Join(s.root, "home"), filepath.Join(s.root, "app")
	tmp := filepath.Join(s.root, "tmp")
	if err := furnish(home, s.git); err != nil {
		return err
	}
	os.RemoveAll(tmp)
	os.MkdirAll(tmp, 0o700)
	if len(st.Files) > 20 {
		return errors.New("over 20 files to write")
	}
	for name, text := range st.Files {
		p := inside(home, strings.TrimPrefix(strings.TrimPrefix(name, home), "/"))
		if p == "" || len(text) > 64<<10 {
			return fmt.Errorf("a file that can't be written: %.80q", name)
		}
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			return err
		}
	}
	argv := append(s.argv(c), st.Args...)
	p := exec.Command(argv[0], argv[1:]...)
	p.Dir = filepath.Join(home, "sample")
	path := strings.Join([]string{filepath.Join(app, "node_modules", ".bin"), filepath.Join(app, "node", "bin"), filepath.Join(app, "bin"), "/usr/bin", "/bin"}, ":")
	p.Env = []string{"PATH=" + path, "HOME=" + home, "TMPDIR=" + tmp, "LANG=C.UTF-8", "USER=lab", "LOGNAME=lab", "SHELL=/bin/sh",
		"PYTHONPATH=" + filepath.Join(app, "site"), "PYTHONDONTWRITEBYTECODE=1", "PYTHONUNBUFFERED=1", "PYTHONNOUSERSITE=1"}
	for k, v := range st.Env {
		if !envOK(k) || len(v) > 8<<10 || strings.ContainsRune(v, 0) {
			return fmt.Errorf("a setting that can't be given: %.60q", k)
		}
		p.Env = append(p.Env, k+"="+v)
	}
	p.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := p.StdinPipe()
	if err != nil {
		return err
	}
	out, err := p.StdoutPipe()
	if err != nil {
		return err
	}
	r := &running{s: s, p: p, in: in, out: out, home: home, files: st.Files, ended: make(chan struct{})}
	p.Stderr = &r.stderr
	s.dns.reset()
	r.watch = watchDecoys(home)
	if err := p.Start(); err != nil {
		r.watch.close()
		return err
	}
	s.run = r
	return nil
}

// envOK keeps a setting from being one that changes how the pen itself starts the program.
func envOK(k string) bool {
	if k == "" || len(k) > 100 {
		return false
	}
	for i, c := range []byte(k) {
		if !(c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return !slices.Contains([]string{"PATH", "HOME", "TMPDIR", "PYTHONPATH", "LD_PRELOAD", "LD_LIBRARY_PATH"}, k)
}

// running is a server that's been started.
type running struct {
	s      *served
	p      *exec.Cmd
	in     io.WriteCloser
	out    io.ReadCloser
	home   string
	files  map[string]string
	watch  *watch
	stderr tail
	ended  chan struct{}

	mu     sync.Mutex
	noise  int
	peak   int64
	cpu    int64
	closed bool
}

func (r *running) begin() {
	go r.sample()
	go func() {
		br := bufio.NewReaderSize(r.out, 256<<10)
		for {
			line, err := readLine(br, maxOut)
			if len(line) > 0 {
				if t := bytes.TrimSpace(line); len(t) > 0 && (t[0] == '{' || t[0] == '[') && json.Valid(t) {
					r.s.write(wire{Op: "out", Line: string(t)})
				} else if len(t) > 0 {
					r.mu.Lock()
					r.noise++
					r.mu.Unlock()
					r.stderr.Write(append([]byte("(on its output) "), append(t[:min(len(t), 300)], '\n')...))
				}
			}
			if err != nil {
				if errors.Is(err, errTooLong) {
					r.mu.Lock()
					r.noise++
					r.mu.Unlock()
				}
				break
			}
		}
		io.Copy(io.Discard, r.out)
		r.p.Wait()
		x := Exit{Stderr: r.stderr.String()}
		if ps := r.p.ProcessState; ps != nil {
			x.Code = ps.ExitCode()
			if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				x.Signal = ws.Signal().String()
			}
		}
		r.mu.Lock()
		stopped := r.closed
		r.mu.Unlock()
		if !stopped { // one the pen ended itself is no news
			r.s.send("exit", true, "", x)
		}
		close(r.ended)
	}()
}

func (r *running) write(line string) {
	if len(line) <= maxOut {
		io.WriteString(r.in, strings.ReplaceAll(line, "\n", " ")+"\n")
	}
}

// sample keeps the most memory the server and what it started had, and the processor time.
func (r *running) sample() {
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		rss, cpu := usage(r.p.Process.Pid)
		r.mu.Lock()
		r.peak, r.cpu = max(r.peak, rss), max(r.cpu, cpu)
		r.mu.Unlock()
		select {
		case <-r.ended:
			return
		case <-t.C:
		}
	}
}

// usage adds up a process and everything under it, in bytes and milliseconds.
func usage(pid int) (rss, cpu int64) {
	kids := map[int][]int{}
	stat := map[int][]string{}
	dirs, _ := filepath.Glob("/proc/[0-9]*")
	for _, d := range dirs {
		b, err := os.ReadFile(d + "/stat")
		if err != nil {
			continue
		}
		i := bytes.LastIndexByte(b, ')') // the name before it can have anything in it
		if i < 0 {
			continue
		}
		f := strings.Fields(string(b[i+1:]))
		if len(f) < 22 {
			continue
		}
		id, _ := strconv.Atoi(filepath.Base(d))
		up, _ := strconv.Atoi(f[1])
		stat[id], kids[up] = f, append(kids[up], id)
	}
	queue := []int{pid}
	for i := 0; i < len(queue) && i < 5000; i++ {
		f := stat[queue[i]]
		if f == nil {
			continue
		}
		for _, k := range []int{11, 12, 13, 14} { // user and system, its own and its ended children's
			n, _ := strconv.ParseInt(f[k], 10, 64)
			cpu += n * 10
		}
		pages, _ := strconv.ParseInt(f[21], 10, 64)
		rss += pages * int64(os.Getpagesize())
		queue = append(queue, kids[queue[i]]...)
	}
	return rss, cpu
}

func (s *served) seen() Seen {
	n, count := s.dns.seen()
	out := Seen{Names: n, Lookups: count, Watched: s.dns != nil}
	if r := s.run; r != nil {
		rss, cpu := usage(r.p.Process.Pid) // one that answers at once is done before the first sample
		r.mu.Lock()
		r.peak, r.cpu = max(r.peak, rss), max(r.cpu, cpu)
		out.RSS, out.CPUMs, out.Noise = r.peak, r.cpu, r.noise
		r.mu.Unlock()
		out.Opened, out.Left = r.watch.seen(), left(r.home, r.files)
	}
	return out
}

// stop ends the server and everything it started that's still in its group. What left the group goes
// with the pen.
func (s *served) stop() {
	r := s.run
	if r == nil {
		return
	}
	s.run = nil
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	r.in.Close()
	syscall.Kill(-r.p.Process.Pid, syscall.SIGKILL)
	select {
	case <-r.ended:
	case <-time.After(3 * time.Second): // something outside the group holds its output
		r.out.Close()
	}
	r.watch.close()
}

// tail keeps the end of what's written to it.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 2*maxStderr {
		t.b = append([]byte(nil), t.b[len(t.b)-maxStderr:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.ToValidUTF8(string(t.b[max(0, len(t.b)-maxStderr):]), "")
}

var errTooLong = errors.New("a line over the limit")

func readLine(r *bufio.Reader, most int) ([]byte, error) {
	var out []byte
	for {
		b, err := r.ReadSlice('\n')
		if len(out)+len(b) > most {
			return nil, errTooLong
		}
		out = append(out, b...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return out, err
		}
	}
}

func readWire(r *bufio.Reader) (m wire, err error) {
	b, err := readLine(r, maxLine)
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(b, &m)
}

// Main is `anchor-lab pen`, in two steps. The first has the one right a pen is started with, to listen on
// the name server's port. It takes the port, gives the right up, and starts the program again in its own
// place with the port in hand. A process can't drop a right for all of its threads in a program that
// links C, and a new program has only what the thread that started it had.
func Main(conn io.ReadWriter) error {
	if fd, err := strconv.Atoi(os.Getenv(namesFd)); err == nil {
		os.Unsetenv(namesFd)
		syscall.CloseOnExec(fd)
		return Serve(conn, ServeOptions{NamesFd: fd})
	}
	runtime.LockOSThread()
	fd := -1
	if s, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM, 0); err == nil {
		if syscall.Bind(s, &syscall.SockaddrInet4{Port: 53, Addr: [4]byte{127, 0, 0, 1}}) == nil {
			fd = s
		} else {
			syscall.Close(s)
		}
	}
	// every set of rights to nothing, the one a new program could inherit from included
	head, none := [2]uint32{0x20080522, 0}, [6]uint32{}
	if _, _, e := syscall.Syscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&head)), uintptr(unsafe.Pointer(&none)), 0); e != 0 {
		return fmt.Errorf("the pen can't give up its rights, so it doesn't start: %w", e)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return syscall.Exec(self, os.Args, append(os.Environ(), namesFd+"="+strconv.Itoa(max(fd, 0))))
}

const namesFd = "ANCHOR_LAB_PEN_NAMES" // the port's file, 0 for none
