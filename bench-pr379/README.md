# kcp-go master vs PR #379 benchmark harness

Benchmark-only branch. It does not change kcp-go itself; the workflow clones
xtaci/kcp-go master and PR #379 at run time and builds both.

- `micro/`: golang.org/x/net `ipv4.PacketConn` vs xlib-go `batch.NewPacketConn`, ReadBatch/WriteBatch over loopback.
- `e2e/pps_flood_test.go`: copied into both trees; one Listener + N sessions, echo and sink modes.
- `c10k/`: separate server and client programs (CPU pinning on Linux/NetBSD; macOS has no hard affinity, so they run unpinned).
- `scripts/run_mac_bench.sh`, `scripts/run_c10k.sh`: drivers; `scripts/parse_c10k.py`: turns the job log into benchstat input.

On macOS three builds alternate: `master`, `pr` (default build: xlib-go has no darwin batch implementation, so PR falls back to per-packet syscalls) and `prmmsg` (`-tags experimental_darwin_mmsg`: recvmsg_x/sendmsg_x).

Two more client-side variants run on the PR build only: `prconn` and `prmmsgconn`. The client dials each session over a connected UDP socket (`net.DialUDP`), wraps it with `github.com/xtaci/xlib-go/net/socket/adapters/connected.NewUDPConn` and creates the session with `kcp.NewConn4(..., ownConn=true, conn)`. The server is the same as `pr` / `prmmsg`.
