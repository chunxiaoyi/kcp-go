#!/bin/sh
# micro + e2e on a macOS runner (native build, no VM).
# Branches: master, pr (default build: xlib-go batch unsupported on darwin,
# falls back to per-packet syscalls), prmmsg (-tags experimental_darwin_mmsg:
# recvmsg_x/sendmsg_x). Usage: sh scripts/run_mac_bench.sh <e2e runs>
RUNS=${1:-6}
BRANCHES=${BRANCHES:-"master pr prmmsg prconn prmmsgconn"}
# *conn: PR client sessions dialed over a connected UDP socket (xlib-go
# connected adapter + NewConn4 ownConn=true); the listener side is unchanged.
conn() { case $1 in *conn) echo 1;; *) echo 0;; esac; }
ROOT=$(pwd)
OUT=$ROOT/results
mkdir -p "$OUT"
ulimit -n "$(ulimit -H -n)" 2>/dev/null || ulimit -n 10240
{
  uname -a
  sw_vers
  sysctl hw.model hw.machine hw.ncpu hw.memsize machdep.cpu.brand_string kern.ipc.maxsockbuf net.inet.udp.recvspace net.inet.udp.maxdgram 2>/dev/null
  echo "ulimit -n: $(ulimit -n)"
} > "$OUT/env.txt" 2>&1
cat "$OUT/env.txt"

cd "$OUT"
for m in default mmsg; do
  echo "== micro bench ($m)"
  "$ROOT/bin/micro-$m.test" -test.run XXX -test.bench . -test.benchtime 1000x -test.count 6 -test.timeout 60m 2>&1 | tee micro_bench_$m.txt
  echo "== micro flood ($m)"
  "$ROOT/bin/micro-$m.test" -test.run TestFlood -test.v -test.count 2 -test.timeout 30m 2>&1 | tee micro_flood_full_$m.txt | grep -E "FLOOD|MICRO" | tee micro_flood_$m.txt
done

echo "== e2e"
: > e2e_raw.txt
r=1
while [ $r -le "$RUNS" ]; do
  for c in "echo 64 127.0.0.1:0" "echo 256 127.0.0.1:0" "echo 64 0.0.0.0:0" "sink 64 127.0.0.1:0" "sink 256 127.0.0.1:0"; do
    set -- $c
    if [ $((r % 2)) = 1 ]; then order="$BRANCHES"; else order=$(echo $BRANCHES | awk '{for(i=NF;i>0;i--) printf "%s ", $i}'); fi
    for b in $order; do
      out=$(KCP_PPS_CONNECTED=$(conn $b) KCP_PPS=1 KCP_PPS_MODE=$1 KCP_PPS_SESSIONS=$2 KCP_PPS_LISTEN=$3 KCP_PPS_DUR=5s \
        "$ROOT/bin/e2e-$b.test" -test.run TestPPSFlood -test.v -test.timeout 5m 2>&1)
      line=$(echo "$out" | grep "PPS ")
      echo "$out" | grep "PPSERR" | sed "s/^/branch=$b run=$r mode=$1 sessions=$2 /" >> e2e_errors.txt
      [ -n "$line" ] || line="mode=$1 sessions=$2 listen=$3 FAILED"
      echo "branch=$b run=$r ${line#*PPS }" | tee -a e2e_raw.txt
    done
  done
  r=$((r + 1))
done

echo "== e2e GOGC=20"
: > e2e_gogc20_raw.txt
r=1
while [ $r -le "$RUNS" ]; do
  for b in $BRANCHES; do
    line=$(KCP_PPS_CONNECTED=$(conn $b) GOGC=20 KCP_PPS=1 KCP_PPS_MODE=echo KCP_PPS_SESSIONS=64 KCP_PPS_DUR=5s \
      "$ROOT/bin/e2e-$b.test" -test.run TestPPSFlood -test.v -test.timeout 5m 2>&1 | grep "PPS ")
    echo "branch=$b run=$r ${line#*PPS }" | tee -a e2e_gogc20_raw.txt
  done
  r=$((r + 1))
done
[ -f e2e_errors.txt ] && { echo "== e2e errors"; head -50 e2e_errors.txt; }
echo "== bench done"
