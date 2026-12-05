#!/bin/sh
# Runs inside the NetBSD VM. Binaries were cross-compiled on the host.
# Usage: sh scripts/run_vm.sh <e2e runs>
RUNS=${1:-6}
ROOT=$(pwd)
OUT=$ROOT/results
mkdir -p "$OUT"
ulimit -n "$(ulimit -H -n)" 2>/dev/null
# Allow 4 MiB socket buffers like the Linux run (default kern.sbmax is 256 KiB).
sysctl -w kern.sbmax=33554432 >/dev/null 2>&1
# Optional: deepen the IP input/loopback queue (default 256), which otherwise
# overflows with ENOBUFS under bursts. Controlled by IFQ_MAXLEN.
if [ -n "$IFQ_MAXLEN" ] && [ "$IFQ_MAXLEN" != default ]; then
  sysctl -w net.inet.ip.ifq.maxlen="$IFQ_MAXLEN"
fi

{
  uname -a
  sysctl hw.model hw.ncpu hw.physmem64 kern.sbmax net.inet.udp.recvspace net.inet.udp.sendspace net.inet.ip.ifq.maxlen kern.timecounter.hardware kern.timecounter.choice
  echo "ulimit -n: $(ulimit -n)"
} > "$OUT/env.txt" 2>&1
cat "$OUT/env.txt"

cd "$OUT"
echo "== micro bench"
"$ROOT/bin/micro.test" -test.run XXX -test.bench . -test.benchtime 1000x -test.count 6 -test.timeout 60m 2>&1 | tee micro_bench.txt
echo "== micro flood"
"$ROOT/bin/micro.test" -test.run TestFlood -test.v -test.count 2 -test.timeout 30m 2>&1 | tee micro_flood_full.txt | grep FLOOD | tee micro_flood.txt

echo "== e2e"
: > e2e_raw.txt
r=1
while [ $r -le "$RUNS" ]; do
  for c in "echo 64 127.0.0.1:0" "echo 256 127.0.0.1:0" "echo 64 0.0.0.0:0" "sink 64 127.0.0.1:0" "sink 256 127.0.0.1:0"; do
    set -- $c
    for b in master pr; do
      out=$(KCP_PPS=1 KCP_PPS_MODE=$1 KCP_PPS_SESSIONS=$2 KCP_PPS_LISTEN=$3 KCP_PPS_DUR=5s \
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
  for b in master pr; do
    line=$(GOGC=20 KCP_PPS=1 KCP_PPS_MODE=echo KCP_PPS_SESSIONS=64 KCP_PPS_DUR=5s \
      "$ROOT/bin/e2e-$b.test" -test.run TestPPSFlood -test.v -test.timeout 5m 2>&1 | grep "PPS ")
    echo "branch=$b run=$r ${line#*PPS }" | tee -a e2e_gogc20_raw.txt
  done
  r=$((r + 1))
done

echo "== alloc profiles (echo, 64 sessions)"
for b in master pr; do
  KCP_PPS=1 KCP_PPS_MODE=echo KCP_PPS_DUR=3s "$ROOT/bin/e2e-$b.test" -test.run TestPPSFlood \
    -test.memprofile "mem_$b.prof" -test.memprofilerate 4096 >/dev/null 2>&1
done
echo done
