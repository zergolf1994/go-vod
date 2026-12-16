"""Same-Linux-host HTTP benchmark; Docker cgroup CPU/memory, no origin credentials."""
import argparse, concurrent.futures, json, statistics, subprocess, time, urllib.request
from pathlib import Path

def request(base, path):
    start = time.perf_counter()
    with urllib.request.urlopen(base + path, timeout=30) as response:
        count = len(response.read())
        if response.status != 200:
            raise RuntimeError(response.status)
    return (time.perf_counter() - start) * 1000, count

def resources(container):
    # Read cgroup v2 accounting directly instead of sampling percentages.
    def read(path):
        return subprocess.check_output(['docker','exec',container,'cat',path], text=True).strip()
    cpu = dict(line.split() for line in read('/sys/fs/cgroup/cpu.stat').splitlines())
    return {'cpu_usec':int(cpu['usage_usec']), 'memory_bytes':int(read('/sys/fs/cgroup/memory.current')),
            'memory_peak_bytes':int(read('/sys/fs/cgroup/memory.peak'))}

def measure(base, container, path, count, concurrency):
    before = resources(container)
    start = time.perf_counter()
    with concurrent.futures.ThreadPoolExecutor(max_workers=concurrency) as pool:
        rows = list(pool.map(lambda _: request(base,path), range(count)))
    elapsed = time.perf_counter() - start
    after = resources(container)
    times = sorted(row[0] for row in rows)
    return {'requests':count,'concurrency':concurrency,'elapsed_seconds':elapsed,
            'requests_per_second':count/elapsed,'mib_per_second':sum(r[1] for r in rows)/elapsed/(1<<20),
            'p50_ms':statistics.median(times),'p95_ms':times[max(0,int(len(times)*.95)-1)],
            'cpu_seconds':(after['cpu_usec']-before['cpu_usec'])/1e6,
            'memory_bytes':after['memory_bytes'],'memory_peak_bytes':after['memory_peak_bytes']}

def main():
    p=argparse.ArgumentParser()
    p.add_argument('--count',type=int,default=300)
    p.add_argument('--out',default='.build/benchmark.json')
    a=p.parse_args()
    report={'note':'Both services in Docker Linux on the same host; one C worker, Go GOMAXPROCS=1. Each uses a 64 MiB metadata cache and a 48 MiB response cache. Both generate video segments on demand. Small AVC/AAC fixture, HTTP over Docker port forwarding. Cold means application cache only; OS page cache is warm. No production capacity claim.', 'results':{}}
    for name,container,base in [('c','go-vod-c-benchmark','http://127.0.0.1:18993'),('go','go-vod-benchmark','http://127.0.0.1:18992')]:
        row={}
        for kind,path in [('manifest','/hls/av.mp4/index-v1-a1.m3u8'),('segment','/hls/av.mp4/seg-1-v1-a1.ts')]:
            # Reset application caches separately for each endpoint. Only these
            # explicitly named disposable test containers are restarted.
            subprocess.run(['docker','restart',container],check=True,stdout=subprocess.DEVNULL)
            for _ in range(40):
                try:
                    request(base,'/healthz'); break
                except Exception: time.sleep(.1)
            row[kind+'_cold']=measure(base,container,path,1,1)
            row[kind+'_warm_serial']=measure(base,container,path,a.count,1)
            row[kind+'_warm_concurrent']=measure(base,container,path,a.count,8)
        report['results'][name]=row
    Path(a.out).write_text(json.dumps(report,indent=2),encoding='utf-8')
    print(json.dumps(report,indent=2))
if __name__=='__main__':main()
