#!/bin/sh
# C10K echo test on NetBSD: one pinned server, several pinned client
# processes, master and PR #379 alternated inside the same VM boot.
# Env knobs (defaults in brackets):
#   TIERS ["64 1000 5000 10000"] total sessions
#   MODES ["fixed max"]  fixed = total ~RATE msg/s via think time, max = no think
#   REPS [3] DUR [10] RATE [40000] NCLI [4] IFQ_MAXLEN [4096]
#   SRV_CPUS [0,1] CLI_CPUS [2,3] SRV_PROCS [2] CLI_PROCS [2]
#   PROFILE_TIERS ["64 10000"] (max mode, one extra run per branch with pprof)
set -u
TIERS=${TIERS:-"64 1000 5000 10000"}
MODES=${MODES:-"fixed max"}
REPS=${REPS:-3}
DUR=${DUR:-10}
RATE=${RATE:-40000}
NCLI=${NCLI:-4}
IFQ_MAXLEN=${IFQ_MAXLEN:-4096}
SRV_CPUS=${SRV_CPUS:-0,1}
CLI_CPUS=${CLI_CPUS:-2,3}
SRV_PROCS=${SRV_PROCS:-2}
CLI_PROCS=${CLI_PROCS:-2}
PROFILE_TIERS=${PROFILE_TIERS:-"64 10000"}
# CLIENT_BR: "same" = client built from the same branch as the server;
# "master" = every run uses the master client, so only the server differs.
CLIENT_BR=${CLIENT_BR:-same}
DIAG_TIERS=${DIAG_TIERS:-"64 1000 10000"}
# BRANCHES: binaries bin/c10k-{srv,cli}-<branch> to alternate, in order.
BRANCHES=${BRANCHES:-"master pr"}
OS=$(uname -s)
SUDO=""; [ "$OS" = Darwin ] && SUDO=sudo
if [ "$OS" = Darwin ]; then DIAG_TIERS=""; fi  # no ktrace; dtrace needs SIP off
BIN=$(pwd)/bin
OUT=$(pwd)/results/c10k
mkdir -p "$OUT/prof" "$OUT/logs"

echo "== env"
uname -a
if [ "$OS" = Darwin ]; then
  sw_vers
  sysctl hw.model hw.machine hw.ncpu hw.physicalcpu hw.perflevel0.physicalcpu hw.perflevel1.physicalcpu hw.memsize machdep.cpu.brand_string 2>/dev/null
else
  sysctl hw.model hw.ncpu hw.physmem64 kern.timecounter.hardware kern.timecounter.choice
fi
if [ "$OS" = NetBSD ] && [ "${FORCE_TSC:-0}" = 1 ] && [ "$(sysctl -n kern.timecounter.hardware)" != TSC ]; then
  # NetBSD rates the TSC unusable on some hosts (q=-100) and falls back to
  # the ACPI PM timer, which costs a VM exit per clock read. Force it and
  # check the clock never steps backwards across CPUs.
  echo "FORCE_TSC: was $(sysctl -n kern.timecounter.hardware)"
  sysctl -w kern.timecounter.hardware=TSC
  sysctl kern.timecounter.hardware
fi
if [ "$OS" = NetBSD ] && [ "${REQUIRE_TSC:-0}" = 1 ] && [ "$(sysctl -n kern.timecounter.hardware)" != TSC ]; then
  echo "SKIP: timecounter is $(sysctl -n kern.timecounter.hardware), not TSC (host CPU too slow to compare)"
  exit 0
fi
if [ "$OS" = Darwin ]; then
  $SUDO sysctl -w kern.maxfiles=200000 kern.maxfilesperproc=150000
  $SUDO sysctl -w kern.ipc.maxsockbuf=${MAXSOCKBUF:-67108864}
  $SUDO sysctl -w net.inet.ip.intr_queue_maxlen=${IFQ_MAXLEN_DARWIN:-4096} 2>/dev/null
  sysctl kern.maxfiles kern.maxfilesperproc kern.ipc.maxsockbuf kern.ipc.nmbclusters net.inet.udp.recvspace net.inet.udp.maxdgram net.inet.ip.intr_queue_maxlen 2>/dev/null
else
  sysctl -w kern.maxfiles=200000
  sysctl -w kern.sbmax=33554432
  if [ "$IFQ_MAXLEN" != default ]; then sysctl -w net.inet.ip.ifq.maxlen=$IFQ_MAXLEN; fi
  sysctl net.inet.ip.ifq.maxlen net.inet.udp.recvspace net.inet.udp.sendspace
fi
ulimit -n 100000 || ulimit -n "$(ulimit -H -n)"
echo "ulimit -n: $(ulimit -n)"
echo "client build: $CLIENT_BR"
echo "layout: server cpus=$SRV_CPUS GOMAXPROCS=$SRV_PROCS; $NCLI clients cpus=$CLI_CPUS GOMAXPROCS=$CLI_PROCS; dur=${DUR}s rate(fixed)=$RATE msg/s"
cat results/revisions.txt 2>/dev/null

port=20000
run_one() { # br tier mode rep profile(0/1/2=ktrace)
  br=$1 tier=$2 mode=$3 rep=$4 pf=$5
  cbr=$br; [ "$CLIENT_BR" != same ] && cbr=$CLIENT_BR
  port=$((port + 1))
  per=$((tier / NCLI))
  think=0s
  if [ "$mode" = fixed ]; then
    # think (us) so that tier sessions together send ~RATE msg/s
    think=$((tier * 1000000 / RATE))us
  fi
  tag="br=$br tier=$tier mode=$mode rep=$rep"
  d=$OUT/logs/$br-$tier-$mode-$rep-$pf
  mkdir -p $d
  sprof=""; cprof=""
  if [ "$pf" = 1 ]; then
    sprof="-cpuprofile $OUT/prof/srv-$br-$tier.prof"
    cprof="-cpuprofile $OUT/prof/cli-$br-$tier.prof"
  fi
  GOMAXPROCS=$SRV_PROCS $BIN/c10k-srv-$br -addr 127.0.0.1:$port -cpus $SRV_CPUS -tag "$br/$tier/$mode/$rep" $sprof > $d/srv.log 2>&1 &
  spid=$!
  i=0; while ! grep -q READY $d/srv.log 2>/dev/null; do sleep 0.2; i=$((i+1)); [ $i -gt 100 ] && break; done
  cpids=""
  c=0
  while [ $c -lt $NCLI ]; do
    p=""; [ $c = 0 ] && p="$cprof"
    GOMAXPROCS=$CLI_PROCS $BIN/c10k-cli-$cbr -addr 127.0.0.1:$port -sessions $per -cpus $CLI_CPUS -think $think -spread 2s -id $c $p > $d/cli$c.log 2>&1 &
    cpids="$cpids $!"
    c=$((c + 1))
  done
  i=0
  while [ "$(cat $d/cli*.log 2>/dev/null | grep -c CONNECTED)" -lt $NCLI ]; do
    sleep 0.5; i=$((i+1)); [ $i -gt 240 ] && break
  done
  sleep 3
  u0=$(netstat -s -p udp | grep -i 'full socket' | awk '{print $1}')
  kill -USR1 $spid $cpids
  if [ "$pf" = 2 ]; then
    # syscall census: which batch/single syscalls ran and how many
    # messages each returned (RET value = messages for *mmsg).
    set -- $cpids
    sleep 2
    ktrace -t c -f $d/srv.kt -p $spid; ktrace -t c -f $d/cli.kt -p $1
    sleep 2
    ktrace -C
    for who in srv cli; do
      kdump -f $d/$who.kt 2>/dev/null | awk -v who=$who -v tag="$tag" '$4=="RET"{n[$5]++; if ($6+0>0) s[$5]+=$6; if ($6=="-1") e[$5]++}
        END{for (k in n) printf "DIAG %s side=%s call=%s calls=%d sum_ret=%d errs=%d\n", tag, who, k, n[k], s[k], e[k]}'
    done
    sleep $((DUR - 4))
  else
    sleep $DUR
  fi
  if [ "$OS" = Darwin ]; then
    vm="pages_free=$(vm_stat | awk '/Pages free/{gsub(/\./,"",$3); print $3}') swap_used=$(sysctl -n vm.swapusage | awk '{print $6}')"
  else
    vm=$(vmstat -s 2>/dev/null | egrep 'pages free$|swap pages in use' | awk '{v=$1; $1=""; s=substr($0,2); gsub(/ /,"_",s); printf "%s=%s ", s, v}')
  fi
  kill -USR2 $spid $cpids
  sleep 1
  u1=$(netstat -s -p udp | grep -i 'full socket' | awk '{print $1}')
  echo "RUN $tag think=$think udp_fullsock_drops=$(( ${u1:-0} - ${u0:-0} )) $vm"
  if [ "$OS" = Darwin ] && [ "$rep" = 1 ] && [ "$pf" = 0 ]; then
    set -- $cpids
    echo "AFFINITY $tag unpinned (darwin has no hard affinity)"
    echo "LWPS $tag server=$(ps -M -p $spid 2>/dev/null | tail -n +2 | wc -l | tr -d ' ') client0=$(ps -M -p $1 2>/dev/null | tail -n +2 | wc -l | tr -d ' ')"
  elif [ "$rep" = 1 ] && [ "$pf" = 0 ]; then
    echo "AFFINITY $tag server: $(schedctl -p $spid 2>&1 | grep -i affin | sort | uniq -c | tr -s ' ' | tr '\n' ';')"
    set -- $cpids
    echo "AFFINITY $tag client0: $(schedctl -p $1 2>&1 | grep -i affin | sort | uniq -c | tr -s ' ' | tr '\n' ';')"
    echo "LWPS $tag server=$(schedctl -p $spid 2>/dev/null | grep -ci 'LID') client0=$(schedctl -p $1 2>/dev/null | grep -ci 'LID')"
  fi
  kill -TERM $spid $cpids 2>/dev/null
  wait
  sed "s|^|  |" $d/srv.log | head -20
  for f in $d/cli*.log; do sed "s|^|  |" $f | head -20; done
}

echo "== c10k"
for tier in $TIERS; do
  for mode in $MODES; do
    r=1
    while [ $r -le $REPS ]; do
      if [ $((r % 2)) = 1 ]; then order="$BRANCHES"; else order=$(echo $BRANCHES | awk '{for(i=NF;i>0;i--) printf "%s ", $i}'); fi
      for br in $order; do run_one $br $tier $mode $r 0; done
      r=$((r + 1))
    done
  done
done

echo "== diag"
for tier in $DIAG_TIERS; do
  for br in $BRANCHES; do run_one $br $tier max 1 2; done
done

echo "== profile"
for tier in $PROFILE_TIERS; do
  for br in $BRANCHES; do run_one $br $tier max 1 1; done
done
ls -la $OUT/prof
echo "== profile-b64"
for f in $OUT/prof/*.prof; do
  [ -s "$f" ] || continue
  echo "BEGIN64 $(basename $f)"
  uuencode -m "$f" "$(basename $f)"
  echo "END64 $(basename $f)"
done
echo "== done"
