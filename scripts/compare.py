"""Read-only HTTP/decoded-media differential checks against the pinned C oracle."""
import argparse, concurrent.futures, hashlib, json, re, statistics, struct, subprocess, time
import urllib.error, urllib.request, urllib.parse
import xml.etree.ElementTree as ET
from pathlib import Path

def fetch(base, path):
    try:
        with urllib.request.urlopen(base+path, timeout=20) as response:
            return response.status, response.read(), response.headers.get('Content-Type', '')
    except urllib.error.HTTPError as error:
        return error.code, error.read(), error.headers.get('Content-Type', '')

def playlist(data):
    text=data.decode('utf-8')
    return {'durations':re.findall(r'#EXTINF:([0-9.]+)', text),
            'segments':[urllib.parse.urlsplit(line).path.rsplit('/',1)[-1] for line in text.splitlines() if line and not line.startswith('#')],
            'media_sequence': re.findall(r'#EXT-X-MEDIA-SEQUENCE:(\d+)',text),
            'endlist':'#EXT-X-ENDLIST' in text}

def frames(url):
    args=['ffmpeg','-v','error','-i',url,'-map','0:v:0','-an','-fps_mode','passthrough','-f','framemd5','-']
    p=subprocess.run(args,stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=90)
    if p.returncode:
        raise RuntimeError(p.stderr.decode(errors='replace'))
    return [line.rsplit(',',1)[-1].strip() for line in p.stdout.decode().splitlines() if line and not line.startswith('#')]

def audio(url):
    p=subprocess.run(['ffmpeg','-v','error','-i',url,'-map','0:a:0','-vn','-c:a','pcm_s16le','-f','s16le','-'],stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=90)
    if p.returncode:
        raise RuntimeError(p.stderr.decode(errors='replace'))
    return {'pcm_bytes':len(p.stdout),'pcm_sha256':hashlib.sha256(p.stdout).hexdigest()}

def packet_timing(url,kind):
    p=subprocess.run(['ffprobe','-v','error','-select_streams',kind+':0','-show_packets','-show_entries','packet=pts_time,dts_time,duration_time,size','-of','json',url],stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=90)
    if p.returncode:
        raise RuntimeError(p.stderr.decode(errors='replace'))
    packets=json.loads(p.stdout)['packets']
    first=float(packets[0].get('pts_time',0)) if packets else 0
    timeline=[(round(float(x.get('pts_time',0)),6),round(float(x.get('dts_time',0)),6),round(float(x.get('duration_time',0)),6)) for x in packets]
    return {'packets':len(packets),'first_pts':first,'timeline':timeline}

def dash_manifest(data):
    ns={'d':'urn:mpeg:dash:schema:mpd:2011'}
    root=ET.fromstring(data)
    result={'duration':root.get('mediaPresentationDuration'),'profiles':root.get('profiles'),'representations':[]}
    def filename(url):
        return re.sub(r'-x\d+(?=\.|$)','',urllib.parse.urlsplit(url).path.rsplit('/',1)[-1])
    for period in root.findall('d:Period',ns):
        for adaptation in period.findall('d:AdaptationSet',ns):
            for rep in adaptation.findall('d:Representation',ns):
                node=rep.find('d:SegmentTemplate',ns)
                if node is None: node=adaptation.find('d:SegmentTemplate',ns)
                if node is None: node=rep.find('d:SegmentList',ns)
                row={'id':re.sub(r'-x\d+$','',rep.get('id','')),'codecs':rep.get('codecs','').lower(),'period':period.get('start','PT0S'),'timeline':[],'segments':[]}
                if node is not None:
                    timeline=node.find('d:SegmentTimeline',ns)
                    number=int(node.get('startNumber','1'));scale=int(node.get('timescale','1'));clock=0
                    if timeline is not None:
                        for entry in timeline.findall('d:S',ns):
                            clock=int(entry.get('t',clock));duration=int(entry.get('d','0'))
                            for _ in range(min(100000,int(entry.get('r','0'))+1)):
                                if duration:
                                    row['timeline'].append([round(clock/scale,6),round(duration/scale,6)])
                                    template=node.get('media','')
                                    if template: row['segments'].append(filename(template.replace('$Number$',str(number)).replace('$RepresentationID$',rep.get('id',''))))
                                clock+=duration;number+=1
                    urls=node.findall('d:SegmentURL',ns)
                    if urls: row['segments']=[filename(x.get('media','')) for x in urls]
                    initialization=node.get('initialization','')
                    init=node.find('d:Initialization',ns)
                    if init is not None:initialization=init.get('sourceURL','')
                    row['initialization']=filename(initialization.replace('$RepresentationID$',rep.get('id','')))
                result['representations'].append(row)
    result['representations'].sort(key=lambda x:(x['period'],x['id']))
    return result

def latency(base,path,count=30):
    def once(_):
        start=time.perf_counter();status,data,_=fetch(base,path)
        return (time.perf_counter()-start)*1000,len(data),status
    once(0)
    with concurrent.futures.ThreadPoolExecutor(max_workers=4) as executor:
        rows=list(executor.map(once,range(count)))
    samples=sorted(row[0] for row in rows)
    return {'requests':count,'concurrency':4,'p50_ms':statistics.median(samples),'p95_ms':samples[int(len(samples)*.95)-1], 'statuses': sorted(set(row[2] for row in rows))}

def fragment_timing(base,version,delay=0):
    suffix=f'-p{delay}' if delay else ''
    status,data,_=fetch(base,f'/dash/av.mp4/fragment-1-v1{suffix}-x{version}.m4s')
    if status!=200: raise RuntimeError(f'DASH x{version} returned {status}')
    boxes={}
    def scan(data):
        pos=0
        while pos+8<=len(data):
            size=struct.unpack_from('>I',data,pos)[0];kind=data[pos+4:pos+8]
            if size<8 or size>len(data)-pos:raise RuntimeError('invalid fragment box')
            value=data[pos:pos+size]
            boxes[kind]=value
            if kind in [b'moof',b'traf']:scan(value[8:])
            pos+=size
    scan(data)
    scale=struct.unpack_from('>I',boxes[b'sidx'],16)[0]
    tfdt=boxes[b'tfdt'];clock=struct.unpack_from('>Q' if tfdt[8] else '>I',tfdt,12)[0]
    trun=boxes[b'trun'];flags=int.from_bytes(trun[9:12],'big');count=struct.unpack_from('>I',trun,12)[0]
    pos=16+(4 if flags&1 else 0)+(4 if flags&4 else 0)
    rows=[]
    for _ in range(count):
        row={}
        for mask,name in [(0x100,'duration'),(0x200,'size'),(0x400,'flags'),(0x800,'cts')]:
            if flags&mask:
                row[name]=struct.unpack_from('>i' if name=='cts' and trun[8] else '>I',trun,pos)[0];pos+=4
        rows.append([round(row.get('duration',0)/scale,6),row.get('size'),round(row.get('cts',0)/scale,6)])
    return {'brand':boxes[b'styp'][8:12].decode(),'decode_time':round(clock/scale,6),'trun_version':trun[8],'samples':rows}

def main():
    p=argparse.ArgumentParser();p.add_argument('--c',default='http://127.0.0.1:18989');p.add_argument('--go',default='http://127.0.0.1:18990');p.add_argument('--out',default='.build/comparison.json');a=p.parse_args()
    report={'c':a.c,'go':a.go,'source_commit':'1d1c3b33a442218f603dc47c630b7fb9526fda78','checks':[]}
    paths=['/healthz','/hls/av.mp4/master.m3u8','/hls/av.mp4/index-v1-a1.m3u8','/hls/av.mp4/seg-1-v1-a1.ts','/dash/av.mp4/manifest.mpd','/hds/av.mp4/manifest.f4m','/mss/av.mp4/manifest','/thumb/av.mp4/thumb-1000-w80.jpg','/sprite/av.mp4/sprite.vtt','/sprite/av.mp4/sprite-1.jpg','/volume_map/av.mp4/volume_map.csv','/hls/missing.mp4/master.m3u8']
    for path in paths:
        c,cb,cm=fetch(a.c,path);g,gb,gm=fetch(a.go,path)
        row={'path':path,'c_status':c,'go_status':g,'status_equal':c==g,'c_mime':cm,'go_mime':gm,'c_bytes':len(cb),'go_bytes':len(gb)}
        if path.endswith('index-v1-a1.m3u8') and c==g==200:
            row.update(c_playlist=playlist(cb),go_playlist=playlist(gb),playlist_equal=playlist(cb)==playlist(gb))
        if path.endswith('manifest.mpd') and c==g==200:
            cd,gd=dash_manifest(cb),dash_manifest(gb)
            row.update(c_mpd=cd,go_mpd=gd,mpd_equal=cd==gd)
        if path.endswith('.csv') and c==g==200:
            row.update(c_csv=cb.decode(),go_csv=gb.decode(),csv_equal=cb==gb)
        if path.endswith('sprite.vtt') and c==g==200:
            row.update(c_vtt=cb.decode(),go_vtt=gb.decode(),vtt_equal=cb==gb)
        report['checks'].append(row)
    for name,path in [('hls','/hls/av.mp4/index-v1-a1.m3u8'),('dash','/dash/av.mp4/manifest.mpd')]:
        try:
            cf,gf=frames(a.c+path),frames(a.go+path)
            report[name+'_decoded_video']={'c_frames':len(cf),'go_frames':len(gf),'pixel_hashes_equal':cf==gf}
            ct,gt=packet_timing(a.c+path,'v'),packet_timing(a.go+path,'v')
            report[name+'_decoded_video']['absolute_packet_timing_equal']=ct['packets']==gt['packets'] and all(all(abs(x-y)<=0.000022 for x,y in zip(c,g)) for c,g in zip(ct['timeline'],gt['timeline']))
            report[name+'_decoded_video']['first_packet_c']=ct['timeline'][0] if ct['timeline'] else None
            report[name+'_decoded_video']['first_packet_go']=gt['timeline'][0] if gt['timeline'] else None
        except Exception as error:
            report[name+'_decoded_video']={'error':str(error)}
        try:
            ca,ga=audio(a.c+path),audio(a.go+path)
            ct,gt=packet_timing(a.c+path,'a'),packet_timing(a.go+path,'a')
            equal=ct['packets']==gt['packets'] and all(all(abs(x-y)<=0.000022 for x,y in zip(c,g)) for c,g in zip(ct['timeline'],gt['timeline']))
            report[name+'_decoded_audio']={'c':ca,'go':ga,'pcm_equal':ca==ga,'c_packets':ct['packets'],'go_packets':gt['packets'],'c_first_pts':ct['first_pts'],'go_first_pts':gt['first_pts'],'absolute_packet_timing_equal':equal}
            if not equal:
                report[name+'_decoded_audio']['first_timing_differences']=[{'packet':i,'c':c,'go':g} for i,(c,g) in enumerate(zip(ct['timeline'],gt['timeline'])) if c!=g][:10]
        except Exception as error:
            report[name+'_decoded_audio']={'error':str(error)}
    report['dash_url_versions']=[]
    for version,delay in [(1,0),(2,0),(3,0),(1,90000),(2,90000),(3,90000)]:
        try:
            c,g=fragment_timing(a.c,version,delay),fragment_timing(a.go,version,delay)
            report['dash_url_versions'].append({'version':version,'pts_delay':delay,'equal':c==g,'c':c,'go':g})
        except Exception as error:
            report['dash_url_versions'].append({'version':version,'pts_delay':delay,'equal':False,'error':str(error)})
    report['warm_http_latency']={'note':'C in Linux container, Go on native host; not an OS-controlled performance comparison','c':latency(a.c,'/hls/av.mp4/seg-1-v1-a1.ts'),'go':latency(a.go,'/hls/av.mp4/seg-1-v1-a1.ts')}
    Path(a.out).parent.mkdir(parents=True,exist_ok=True);Path(a.out).write_text(json.dumps(report,indent=2),encoding='utf-8')
    failed=[x['path'] for x in report['checks'] if not(x['status_equal'] and x.get('playlist_equal',True) and x.get('mpd_equal',True) and x.get('csv_equal',True) and x.get('vtt_equal',True))]
    for n in ['hls','dash']:
        if not(report.get(n+'_decoded_video',{}).get('pixel_hashes_equal',False) and report.get(n+'_decoded_video',{}).get('absolute_packet_timing_equal',False)):failed.append(n+'_decoded_video')
        if not(report.get(n+'_decoded_audio',{}).get('pcm_equal',False) and report.get(n+'_decoded_audio',{}).get('absolute_packet_timing_equal',False)):failed.append(n+'_decoded_audio')
    if not all(row['equal'] for row in report['dash_url_versions']):failed.append('dash_url_versions')
    print(json.dumps({'report':a.out,'failures':failed,'video':{n:report[n+'_decoded_video'] for n in ['hls','dash']},'audio':{n:report[n+'_decoded_audio'] for n in ['hls','dash']}},indent=2))
    return 1 if failed else 0

if __name__=='__main__':raise SystemExit(main())
