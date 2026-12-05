# Convert results/e2e_raw.txt into benchstat-format files (one per branch).
import sys, collections
raw = sys.argv[1]; outdir = sys.argv[2]
keys = [("in_pps","in-pkts/s"),("msgs_per_s","msgs/s"),("mallocs_per_inpkt","allocs/pkt"),
        ("bytes_per_inpkt","B/pkt"),("alloc_MBps","alloc-MB/s"),("gc_per_s","GCs/s"),
        ("gc_pause_ms","gc-pause-ms"),("heap_peak_KB","heap-peak-KB"),("cpu_us_per_inpkt","cpu-µs/pkt")]
files = collections.defaultdict(list)
for line in open(raw):
    kv = dict(t.split("=",1) for t in line.split() if "=" in t)
    if "in_pps" not in kv: continue
    lis = "lo" if kv["listen"].startswith("127") else "any"
    name = f"BenchmarkPPS/mode={kv['mode']}/sessions={kv['sessions']}/listen={lis}"
    vals = " ".join(f"{kv[k]} {u}" for k,u in keys)
    files[kv["branch"]].append(f"{name} 1 {vals}")
for b, lines in files.items():
    with open(f"{outdir}/e2e_{b}.txt","w") as f:
        f.write("goos: linux\ngoarch: amd64\npkg: kcp-go\n" + "\n".join(lines) + "\n")
