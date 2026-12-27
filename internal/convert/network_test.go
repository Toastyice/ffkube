package convert

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const blockEnv = "FFKUBE_TEST_BLOCK_NETWORK"

// blockedMain is the test program itself in a second process, because nothing can give the
// network back. It becomes the command among its arguments, after blocking the network.
func blockedMain() {
	l, err := net.Listen("tcp", "127.0.0.1:0") // like the progress, before
	must(err)
	must(BlockNetwork())
	if _, err := net.Dial("tcp", l.Addr().String()); err == nil {
		panic("Go still opens a connection")
	}
	for _, call := range []uintptr{unix.SYS_IO_URING_SETUP, x32 | unix.SYS_SOCKET} {
		if _, _, errno := unix.Syscall(call, 1, 0, 0); errno != unix.EPERM {
			panic(fmt.Sprintf("system call %d: %v", call, errno))
		}
	}
	path, err := exec.LookPath(os.Args[1])
	must(err)
	must(syscall.Exec(path, os.Args[1:], os.Environ()))
}

// Each case is a way that got through to the listener when nothing was blocked, so the
// test runs it both ways.
func TestBlockNetwork(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var calls atomic.Int32
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			calls.Add(1)
			c.Close()
		}
	}()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, addr := t.TempDir(), l.Addr().String()
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	list := write("list.txt", fmt.Sprintf("ffconcat version 1.0\nfile 'tcp://%s'\n", addr))
	playlist := write("list.m3u8", fmt.Sprintf("#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1,\nhttp://%s/a.ts\n#EXT-X-ENDLIST\n", addr))
	picture := []string{"-f", "lavfi", "-i", "testsrc2=s=64x64:d=0.2"}
	for name, args := range map[string][]string{
		"input":    {"-i", "http://" + addr + "/a.mkv", "-f", "null", "-"},
		"output":   append(picture, "-c:v", "mpeg4", "-f", "mpegts", "tcp://"+addr),
		"progress": append(picture, "-progress", "http://"+addr+"/p", "-f", "null", "-"),
		"filter":   {"-f", "lavfi", "-i", `movie=filename=tcp\\://` + strings.Replace(addr, ":", `\\:`, 1), "-f", "null", "-"},
		"list":     {"-protocol_whitelist", "file,tcp", "-safe", "0", "-f", "concat", "-i", list, "-f", "null", "-"},
		"playlist": {"-protocol_whitelist", "file,http,tcp", "-i", playlist, "-f", "null", "-"},
	} {
		run := func(blocked bool) (int32, string) {
			before := calls.Load()
			cmd := exec.CommandContext(t.Context(), self, append([]string{"ffmpeg", "-v", "error", "-nostdin"}, args...)...)
			cmd.Env = append(os.Environ(), blockEnv+"=1")
			if !blocked {
				cmd = exec.CommandContext(t.Context(), "ffmpeg", cmd.Args[2:]...)
			}
			out, _ := cmd.CombinedOutput()
			time.Sleep(50 * time.Millisecond) // for the listener to count
			return calls.Load() - before, string(out)
		}
		if n, out := run(false); n == 0 {
			t.Errorf("%s: without the block, nothing arrived either: %s", name, out)
		}
		if n, out := run(true); n != 0 || strings.Contains(out, "panic") {
			t.Errorf("%s: %d connections in spite of the block: %s", name, n, out)
		}
	}

	// Work without the network goes on as usual.
	cmd := exec.CommandContext(t.Context(), self, "ffmpeg", "-v", "error", "-i", animeClip, "-t", "1", "-c:v", "libx265", "-x265-params", "log-level=error", filepath.Join(dir, "x.mkv"))
	cmd.Env = append(os.Environ(), blockEnv+"=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("a conversion failed: %v: %s", err, out)
	}
}
