#!/usr/bin/env python3
"""Parse a netbsd-c10k Actions job log into a summary table and
benchstat-format files (one per branch).

usage: python3 -I parse_c10k.py actions_job.log outdir
"""
import math, os, re, sys, statistics
from collections import defaultdict

SUB = 8
TS = re.compile(r'^\d{4}-\d\d-\d\dT[\d:.]+Z ')

def kv(line):
    return dict(re.findall(r'(\w+)=(\S+)', line))

def pct(hist, q):
    tot = sum(hist.values())
    if not tot:
        return float('nan')
    acc = 0
    for b in sorted(hist):
        acc += hist[b]
        if acc >= q * tot:
            return 2 ** ((b + 0.5) / SUB)  # bucket midpoint, microseconds
    return float('nan')

def main(log, out):
    os.makedirs(out, exist_ok=True)
    runs = []
    extra = []  # diag / profile runs, kept out of the statistics
    diag = []
    cur = None
    section = 'c10k'
    for raw in open(log, errors='replace'):
        line = TS.sub('', raw.rstrip('\n'))
        s = line.strip()
        if s.startswith('== '):
            section = s[3:].strip()
            cur = None
            continue
        if s.startswith('DIAG '):
            diag.append(kv(s))
            continue
        if s.startswith('RUN '):
            cur = {'run': kv(s), 'cli': [], 'srv': None, 'section': section}
            (runs if section == 'c10k' else extra).append(cur)
        elif cur and s.startswith('SRV '):
            cur['srv'] = kv(s)
        elif cur and s.startswith('CLI '):
            d = kv(s)
            m = re.search(r'hist=(\S*)', s)
            h = {}
            if m and m.group(1):
                for p in m.group(1).split(','):
                    b, c = p.split(':')
                    h[int(b)] = int(c)
            d['hist'] = h
            cur['cli'].append(d)
    agg = defaultdict(list)
    bench = defaultdict(list)
    for r in runs:
        rr, sv = r['run'], r['srv']
        if not sv:
            continue
        key = (int(rr['tier']), rr['mode'], rr['br'])
        hist = defaultdict(int)
        for c in r['cli']:
            for b, v in c['hist'].items():
                hist[b] += v
        f = lambda k: float(sv.get(k, 'nan'))
        row = {
            'in_pps': f('in_pps'), 'msgs_per_s': f('msgs_per_s'),
            'cpu_us_per_pkt': f('cpu_us_per_pkt'), 'cpu_util': f('cpu_util'),
            'mallocs_per_pkt': f('mallocs_per_pkt'), 'bytes_per_pkt': f('bytes_per_pkt'),
            'gc_per_s': f('gc_per_s'), 'gc_pause_ms': f('gc_pause_ms'),
            'heap_peak_MB': f('heap_peak_KB') / 1024, 'srv_rss_MB': f('maxrss_KB') / 1024,
            'alive': f('sessions_alive'), 'retrans': f('retrans'),
            'p50_ms': pct(hist, .5) / 1e3, 'p99_ms': pct(hist, .99) / 1e3, 'p999_ms': pct(hist, .999) / 1e3,
            'cli_rss_MB': sum(float(c.get('maxrss_KB', 0)) for c in r['cli']) / 1024,
            'cli_heap_MB': sum(float(c.get('heap_peak_KB', 0)) for c in r['cli']) / 1024,
            'cli_cpu_util': sum(float(c.get('cpu_util', 0)) for c in r['cli']),
            'cli_io_errs': sum(float(c.get('io_errs', 0)) for c in r['cli']),
            'cli_connected': sum(float(c.get('connected', 0)) for c in r['cli']),
            'udp_drops': float(rr.get('udp_fullsock_drops', 0)),
        }
        agg[key].append(row)
        name = f"BenchmarkC10K/tier={key[0]}/mode={key[1]}"
        units = [('in_pps', 'in-pkts/s'), ('msgs_per_s', 'msgs/s'), ('cpu_us_per_pkt', 'srv-cpu-µs/pkt'),
                 ('cpu_util', 'srv-cpus'), ('mallocs_per_pkt', 'srv-allocs/pkt'), ('bytes_per_pkt', 'srv-B/pkt'),
                 ('gc_per_s', 'srv-GCs/s'), ('gc_pause_ms', 'srv-gc-pause-ms'), ('heap_peak_MB', 'srv-heap-MB'),
                 ('srv_rss_MB', 'srv-rss-MB'), ('p50_ms', 'rtt-p50-ms'), ('p99_ms', 'rtt-p99-ms'),
                 ('p999_ms', 'rtt-p99.9-ms'), ('cli_rss_MB', 'cli-rss-MB'), ('cli_cpu_util', 'cli-cpus')]
        parts = ' '.join(f"{row[k]:.6g} {u}" for k, u in units if not math.isnan(row[k]))
        bench[key[2]].append(f"{name} 1 {parts}")
    for br, lines in bench.items():
        with open(os.path.join(out, f'c10k_{br}.txt'), 'w') as fh:
            fh.write('goos: netbsd\ngoarch: amd64\npkg: kcp-c10k\n')
            fh.write('\n'.join(lines) + '\n')
    cols = ['in_pps', 'msgs_per_s', 'cpu_us_per_pkt', 'cpu_util', 'mallocs_per_pkt', 'gc_per_s', 'gc_pause_ms',
            'heap_peak_MB', 'srv_rss_MB', 'p50_ms', 'p99_ms', 'p999_ms', 'cli_rss_MB', 'cli_connected',
            'alive', 'cli_io_errs', 'udp_drops']
    with open(os.path.join(out, 'c10k_summary.txt'), 'w') as fh:
        fh.write('median of runs (min..max); tier mode branch n\n')
        for key in sorted(agg):
            rows = agg[key]
            fh.write(f"\n{key[0]} {key[1]} {key[2]} n={len(rows)}\n")
            for c in cols:
                vals = [r[c] for r in rows if not math.isnan(r[c])]
                if not vals:
                    continue
                fh.write(f"  {c:16s} {statistics.median(vals):12.4g}  ({min(vals):.4g}..{max(vals):.4g})\n")
        if diag:
            fh.write('\nsyscall census (ktrace, ~2 s inside a max-mode run)\n')
            for d in sorted(diag, key=lambda d: (int(d['tier']), d['side'], d['br'], d['call'])):
                if d['call'] in ('recvmmsg', 'sendmmsg', 'recvfrom', 'sendto', 'recvmsg', 'sendmsg') or 'park' in d['call'] or d['call'].startswith('kevent'):
                    per = int(d['sum_ret']) / max(1, int(d['calls']) - int(d['errs']))
                    fh.write(f"  tier={d['tier']:>5} side={d['side']} br={d['br']:6s} {d['call']:16s} calls={d['calls']:>7} errs={d['errs']:>6} ret_per_ok_call={per:.2f}\n")
        for r in extra:
            sv = r['srv'] or {}
            fh.write(f"\n[{r['section']}] {r['run'].get('br')} tier={r['run'].get('tier')} in_pps={sv.get('in_pps')} cpu_us_per_pkt={sv.get('cpu_us_per_pkt')}\n")
    print(open(os.path.join(out, 'c10k_summary.txt')).read())

if __name__ == '__main__':
    main(sys.argv[1], sys.argv[2])
