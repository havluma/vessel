package main

// Who is at the other end: any program on this machine can reach a loopback port and set the login
// header, so on Linux only a connection of root's gets in (tailscaled runs as root there). Other systems
// have no such check.

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// peerUID is the one user whose connections get in (root; tests, which are not root, set their own).
var peerUID = 0

type peerKey struct{}

// withPeer notes, as a connection comes (http.Server ConnContext), why its peer may not come in
// ("": it may).
func withPeer(ctx context.Context, c net.Conn) context.Context {
	why := ""
	if runtime.GOOS == "linux" {
		why = peerRefused(c)
	}
	return context.WithValue(ctx, peerKey{}, why)
}

// peerOnly answers 403 to a connection withPeer did not let in, says why in log and closes it, so that a
// wrong look does not stay with a connection that is kept.
func peerOnly(h http.Handler, log io.Writer) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		why, looked := r.Context().Value(peerKey{}).(string)
		if !looked {
			why = "its peer was not looked up"
		}
		if why != "" {
			fmt.Fprintln(log, "phone: refused a connection:", why)
			w.Header().Set("Connection", "close")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// peerRefused is why the socket at the other end of c may not come in ("": it is peerUID's). A socket its
// process has closed is listed as root's, so only an established one with an inode counts, and a second
// look shows that it was not being closed during the first.
func peerRefused(c net.Conn) string {
	peer, err := netip.ParseAddrPort(c.RemoteAddr().String())
	here, herr := netip.ParseAddrPort(c.LocalAddr().String())
	if err != nil || herr != nil {
		return "its address is not read"
	}
	look := func() (int, bool) {
		v4, _ := os.ReadFile("/proc/net/tcp")
		v6, _ := os.ReadFile("/proc/net/tcp6") // a v4 connection may be of a v6 socket
		return socketUID(string(v4)+string(v6), peer, here)
	}
	uid, ok := look()
	_, still := look()
	if !ok || !still {
		return "its peer's socket is not found"
	}
	if uid != peerUID {
		return fmt.Sprintf("its peer is uid %d, not %d", uid, peerUID)
	}
	return ""
}

// socketUID is the user of the established socket from local to remote in table (/proc/net/tcp,
// tcp6); ok is false when it is not there.
func socketUID(table string, local, remote netip.AddrPort) (uid int, ok bool) {
	for _, l := range strings.Split(table, "\n") {
		f := strings.Fields(l) // sl local_address rem_address st tx:rx tr:tm retrnsmt uid timeout inode ...
		if len(f) < 10 || f[3] != "01" || f[9] == "0" || procAddr(f[1]) != local || procAddr(f[2]) != remote {
			continue
		}
		uid, err := strconv.Atoi(f[7])
		return uid, err == nil
	}
	return 0, false
}

// procAddr reads "0100007F:20B9": the address in words of the machine's byte order, and the port.
func procAddr(s string) netip.AddrPort {
	at, port, _ := strings.Cut(s, ":")
	b, err := hex.DecodeString(at)
	p, perr := strconv.ParseUint(port, 16, 16)
	if err != nil || perr != nil || len(b)%4 != 0 {
		return netip.AddrPort{}
	}
	for i := 0; i < len(b); i += 4 {
		binary.NativeEndian.PutUint32(b[i:], binary.BigEndian.Uint32(b[i:]))
	}
	ip, _ := netip.AddrFromSlice(b)
	return netip.AddrPortFrom(ip.Unmap(), uint16(p))
}
