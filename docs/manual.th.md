# คู่มือ go-vod

[ตั้งค่าข้ามช่วงภาพขาดและรักษาเสียงตรงภาพใน HLS รุ่น 0.2.2](gaps.th.md)

[ตรวจรอยต่อ การเลื่อนเล่น และ RAM ในรุ่น 0.2.1](playback.th.md)

รันบริการ VOD ด้วยโปรแกรมเดียว ใช้ `config.json` เลือกโหมดและกำหนดเส้นทางแบบ `nginx-vod-module` ได้ โปรแกรมรับ HTTP หรือ HTTPS เอง ไม่ต้องติดตั้ง NGINX และไม่เชื่อม VdoHide หรือ API พอร์ต 8888 อัตโนมัติ

## เริ่มเล่นบน Windows

ไฟล์ตั้งค่าที่ใช้งานคือ `.build/config.json` อยู่ข้าง `.build/go-vod.exe` แก้ไฟล์นี้แล้วเริ่มโปรแกรมใหม่ การ build ซ้ำจะเก็บค่าที่แก้ไว้ ถ้าเพิ่งดาวน์โหลดซอร์ส ให้สร้าง `media/` กับ `mappings/` แล้วใส่ไฟล์สื่อและ mapping เอง ถ้าดาวน์โหลดแพ็กเกจให้แตก ZIP ทั้งชุด สร้างโฟลเดอร์ `media` ข้าง `go-vod.exe` แล้วใส่ MP4 ของคุณลงไป ตัวอย่างด้านล่างใช้ชื่อ `av.mp4`

```powershell
Set-Location D:\Dev\github\go-vod
.\.build\go-vod.exe --check
.\.build\go-vod.exe
```

1. เปิด [healthz](http://127.0.0.1:8889/healthz) ควรได้ `ok`
2. ใช้ VLC หรือ player ที่เล่น HLS ได้ เปิด [HLS master](http://127.0.0.1:8889/hls/av.mp4/master.m3u8) หรือเปิด [MP4 แบบ Range](http://127.0.0.1:8889/pd/av.mp4) ในเบราว์เซอร์
3. หยุดด้วย Ctrl+C หลังแก้ config ให้ตรวจด้วย `--check` และเริ่มโปรแกรมใหม่

ถ้าใช้ Windows จากแพ็กเกจ ZIP ให้เปิด PowerShell ในโฟลเดอร์ที่แตกไฟล์แล้วรัน `.\go-vod.exe` ได้เลย สำหรับ Linux และ macOS ที่ build จากซอร์สให้ใช้ `./.build/go-vod`

Linux ใช้ไฟล์ `linux-amd64` หรือ `linux-arm64` ส่วน macOS ใช้ `darwin-arm64` สำหรับ Apple Silicon และ `darwin-amd64` สำหรับ Intel หลังแตก `.tar.gz` ให้รัน `./go-vod --check` แล้ว `./go-vod` บน Windows x64 ให้เลือก `windows-amd64.zip` ใน `.build/release`

## เลือกโหมดใน config.json

ตัวโปรแกรมหา `config.json` ข้าง executable ก่อน แล้วจึงหาจากโฟลเดอร์ที่สั่งรัน เมื่อเจออัตโนมัติจะอ้างพาธสัมพัทธ์จากที่เก็บไฟล์นั้น ถ้าใช้ `--config path/to/file.json` เองจะอ้างพาธจากโฟลเดอร์ที่สั่งรัน เมื่อไม่พบไฟล์ โปรแกรมใช้ค่าเริ่มต้นภายในกับตัวแปรสภาพแวดล้อม ให้ดูพาธในผล `--check` เสมอ

ใช้ค่า `vod_mode` ที่ระดับหลักเพื่อเลือกต้นทางให้ URL เช่น `/hls/av.mp4/master.m3u8` ถ้าต้องการโหมดเดียว ใช้หนึ่งในสามตัวอย่างต่อไปนี้แทนทั้งไฟล์

| โหมด | ตัวอย่าง JSON ที่พร้อมปรับพาธ | URL ที่เรียก |
|---|---|---|
| local | `{"vod_mode":"local","media_root":"D:/Videos"}` | `/hls/av.mp4/master.m3u8` |
| remote | `{"vod_mode":"remote","vod_upstream_location":"https://media.example.org/files"}` | `/hls/av.mp4/master.m3u8` |
| mapped | `{"vod_mode":"mapped","mapping_url":"./mappings","media_root":"./media"}` | `/hls/sample.json/master.m3u8` |

โปรไฟล์ติดตั้งตั้งระยะ Segment ไว้ 4000 ms เปิด `/mapped/` แบบ accurate จัดรอยต่อที่คีย์เฟรม ข้ามช่องว่างตั้งแต่ 500 ms และเก็บแคช metadata สูงสุด 256 MiB อายุ 365 วัน ตรวจรุ่นต้นทางซ้ำทุก 60 วินาที ดูค่าครบใน `config.json` ตัวอย่างแบบย่อด้านล่างแสดงวิธีใช้หลายโหมดพร้อมกันที่พอร์ตเดียว ตัวอย่างต่อไปนี้ใช้พาธสำหรับแพ็กเกจที่แตกไฟล์แล้ว ส่วน `.build/config.json` ที่สร้างจากซอร์สใช้ `../media` และ `../mappings` เพื่ออ่านโฟลเดอร์เดิมที่รากโปรเจกต์

```json
{
  "listen": "127.0.0.1:8889",
  "vod_mode": "local",
  "media_root": "./media",
  "locations": [
    {"location":"/local/","vod_mode":"local"},
    {"location":"/remote/","vod_mode":"remote","allow_direct_url":true},
    {"location":"/mapped/","vod_mode":"mapped","mapping_url":"./mappings"}
  ]
}
```

- `/local/hls/av.mp4/master.m3u8` และ `/hls/av.mp4/master.m3u8` เปิดไฟล์เดียวกัน
- `/mapped/hls/sample.json/master.m3u8` อ่าน mapping จาก `./mappings/sample.json` โดยใช้ `path` สัมพัทธ์กับ `media_root` สำหรับคลิปในเครื่อง
- `/remote/` รับ URL เต็มตามตัวอย่างด้านล่าง ตั้ง `vod_upstream_location` เพิ่มเมื่อใช้ต้นทางประจำ
- ถ้ากำหนดเฉพาะบาง prefix ให้ใช้ `"locations_only":true` เพื่อให้ URL นอกตารางได้ 404 ยกเว้นสถานะและ health
- ลบ location ที่ไม่ใช้ออกได้ บริการเลือก prefix ที่ตรงกันยาวที่สุด แต่ละ prefix ต้องขึ้นต้นและลงท้ายด้วย `/`

### สร้าง location เหมือนโมดูลเดิม

ถ้าต้องการเรียก `/content/av.mp4/master.m3u8` โดยไม่ใส่ `/hls/` ให้กำหนด `vod` บน location นี้ ตัวอย่างนี้ใช้สองเส้นทางซึ่งอ่านไฟล์เดียวกัน

```json
{
  "listen": "127.0.0.1:8889",
  "vod_mode": "local",
  "locations_only": true,
  "locations": [
    {"location":"/content/","vod":"hls","alias":"./media","vod_segment_duration":4000,"vod_align_segments_to_key_frames":"on"},
    {"location":"/download/","vod":"none","alias":"./media"}
  ]
}
```

`alias` คือโฟลเดอร์ที่นำส่วนที่เหลือของ URL ไปต่อ `/download/av.mp4` จะส่ง MP4 โดยตรง ค่า `vod` รับ `hls`, `dash`, `hds`, `mss`, `thumb`, `sprite`, `volume_map` และ `none` สำหรับ MP4 จะใช้ `pd` หรือ `mp4` ก็ได้ หากไม่กำหนด `vod` ให้ใส่ชื่อ protocol ใน URL

ค่าระดับหลักใช้เป็นค่าเริ่มต้นของแต่ละ location ยกเว้นตัวเลือกเส้นทาง เช่น `vod` และ `friendly_urls` การเปลี่ยนโหมดไม่ย้าย URL และ header ของต้นทางเดิมตามไปด้วย ตั้ง `listen`, `vod_status`, TLS และ log ที่ระดับหลัก ส่วน cache มีงบแยกต่อ location ค่าระยะเวลา segment ใช้มิลลิวินาที ขนาดใช้ไบต์ ยอมรับ boolean หรือ `"on"` และ `"off"` สำหรับสวิตช์ `vod_*` ที่รองรับ ห้ามซ้ำทั้งชื่อเดิมและชื่อ Go ในบล็อกเดียว เช่น `vod_mode` กับ `mode`

ตัวแปร environment และ `.env` ใช้เปลี่ยนค่าระดับหลักได้ โดย process environment มีลำดับสูงกว่า `.env` ตรวจ `PORT`, `LISTEN` และ `VOD_MODE` หากค่าที่เห็นตอนรันต่างจากไฟล์ การระบุโหมด โฟลเดอร์ และ URL ต้นทางใน location โดยตรงมีผลเฉพาะเส้นทางนั้น

## นำ URL ของเซิร์ฟเวอร์ภายนอกมาเล่น

**กรณี API ของคุณที่พอร์ต 8896** ให้แทนเฉพาะ object ของ `/remote/` ใน `locations` ด้วยค่าด้านล่าง ต้นทางต้องเปิดอยู่และส่ง HTTP 206 พร้อม Content-Range ตามคำขอได้

```json
{
  "location": "/remote/",
  "vod_mode": "remote",
  "vod_upstream_location": "http://127.0.0.1:8896/api/files",
  "allow_direct_url": true
}
```

เปิด [ลิงก์ HLS ตัวอย่าง](http://127.0.0.1:8889/remote/hls/eb1271dd2923bb403b88efe9a7a0ff7c/stream/master.m3u8) หลังเริ่ม Go ใหม่ ระบบต่อ `eb1271dd2923bb403b88efe9a7a0ff7c/stream` เข้ากับ base URL ให้อัตโนมัติ หากมี base เดียวให้ปิด `allow_direct_url` และใช้ลิงก์แบบนี้ได้ตลอด

**กรณี URL เต็ม** ให้ใช้ PowerShell เข้ารหัสทั้ง URL รวม query ต้นทาง เช่น

```powershell
$src = 'https://media.example.org/files/av.mp4'
$link = 'http://127.0.0.1:8889/remote/hls/master.m3u8?url=' + [uri]::EscapeDataString($src)
$link
```

นำผลลัพธ์ไปเปิดใน player ที่ตาม redirect ได้ เปลี่ยนส่วน `/remote/hls/master.m3u8` เป็น `/remote/dash/manifest.mpd` หรือ `/remote/pd` ได้เช่นกัน URL ภายนอกแบบนี้รองรับ HTTP พอร์ต 80 และ HTTPS พอร์ต 443 โดยตรวจ IP ที่เชื่อมต่อจริง ห้าม userinfo และไม่ตาม redirect ของต้นทาง ถ้าใช้ localhost, IP ภายในหรือพอร์ตอื่น ให้กำหนด base เต็มใน location ก่อนเพื่อจำกัด host พอร์ต และ path

Go ตอบ 307 ไปยัง path ที่มี token สำหรับขอไฟล์ถัดไป token ใช้ได้ในโปรเซสและเส้นทางนั้น หลัง restart ให้เริ่มจากลิงก์ต้นทางใหม่ อย่าแจก token หรือเก็บ URL ที่มีข้อมูลลับใน log การเรียก `?url=` จะไม่แนบ `upstream_headers` ของเซิร์ฟเวอร์ไปยังต้นทาง

## รับ mapping จากไฟล์หรือ API

ตัวอย่าง `mappings/sample.json` ที่ใช้กับ `/mapped/hls/sample.json/master.m3u8`

```json
{"sequences":[{"clips":[{"type":"source","path":"av.mp4"}]}]}
```

เมื่อต้องการใช้ API ให้นำ `mapping.allow_any_url` ออกจาก location เดิมก่อน แล้วเปลี่ยน `mapping_url` เป็น URL ของ API ได้ เช่น `https://api.example.org/mappings` แล้ว Go จะขอ `/mappings/sample.json` ใช้บริการ mapping ที่เชื่อถือได้เท่านั้น เพราะ mapping กำหนดพาธไฟล์และ URL ที่เซิร์ฟเวอร์จะอ่านได้

### ใช้ไฟล์วิดีโอจาก URL ใน mapping

ไฟล์ JSON อยู่ในเครื่องหรือมาจาก API ก็ได้ ส่วนคลิปใน JSON ชี้ไปยังวิดีโอบน HTTP(S) ที่รองรับ Range ได้โดยตรง ทั้ง `https://host/path` และรูปแบบเดิม `/http/host/path` หรือ `/https/host/path` เมื่อต้องการอ่านไฟล์ในเครื่องที่ชื่อพาธขึ้นต้นด้วย `/http/` จริง ๆ ให้กำหนด `"sourceType":"file"` ในคลิปนั้น

ตัวอย่างไฟล์ `mappings/movie.json` สำหรับ API ภายใน เปลี่ยน `FILE_ID` เป็น ID ของไฟล์

```json
{"sequences":[{"clips":[{"type":"source","path":"/http/127.0.0.1:8896/api/files/FILE_ID/stream"}]}]}
```

ถ้าคุณเป็นผู้ดูแลไฟล์ใน `mappings` เองและต้องใช้หลายโฮสต์ รวมทั้ง localhost, LAN หรือพอร์ตพิเศษอย่าง 8888 ให้แก้เฉพาะ location เดิมใน `.build/config.json` แล้วเริ่ม Go VOD ใหม่หนึ่งครั้ง

```json
{
  "location": "/mapped/",
  "vod_mode": "mapped",
  "mapping_url": "../mappings",
  "vod_metadata_cache": 268435456,
  "mapping": {"allow_any_url": true}
}
```

เมื่อเปิดตัวเลือกนี้ `"path":"/http/host:8888/movie.mp4"` และ `"path":"http://host:8888/movie.mp4"` ใช้ได้เหมือนกัน รองรับ HTTPS ด้วย ใส่ URL ที่ส่ง HTTP Range ได้โดยตรง ไม่ตาม redirect และไม่ส่งต่อ `upstream_headers` ไปยัง URL เหล่านี้ เพิ่มไฟล์ JSON ใหม่ได้โดยไม่ต้องแก้ config รายโฮสต์

ให้สิทธิ์เขียนไฟล์ mapping เฉพาะผู้ดูแลที่เชื่อถือได้ เพราะผู้เขียนไฟล์สั่งให้เซิร์ฟเวอร์อ่าน URL ภายในได้ ชุดติดตั้งเปิดตัวเลือกนี้ใน `/mapped/` ส่วนค่าภายในโปรแกรมเมื่อไม่ได้ระบุคือปิด ใช้ได้เฉพาะโฟลเดอร์ mapping ในเครื่อง ห้ามใช้ร่วมกับ API ที่ส่ง mapping, dynamic/source hooks หรือ `trusted_base_url` และไม่เพิ่มสิทธิ์ให้ `?url=` หรือ `/remote/`

หากต้องการอนุญาตปลายทางภายในเพียงแห่งเดียวสำหรับพาธย่อ ให้ใช้แบบนี้แทน

```json
{
  "location": "/mapped/",
  "vod_mode": "mapped",
  "mapping_url": "../mappings",
  "mapping": {"trusted_base_url":"http://127.0.0.1:8896/api/files"}
}
```

จากนั้นเปิด `http://127.0.0.1:8889/mapped/hls/movie.json/master.m3u8` ไม่ต้องใส่ `?url=` และไม่ต้องเปิด `allow_direct_url` ชื่อไฟล์สัมพัทธ์อย่าง `av.mp4` ยังอ่านจาก `media_root` ได้ตามเดิม

- `mapping.trusted_base_url` อนุญาตเฉพาะ scheme, host, port และขอบเขต path ที่ระบุ สำหรับพาธย่อ ถ้าไม่กำหนดจะใช้ `vod_remote_upstream_location` ที่มีอยู่เป็นฐานที่อนุญาต การตั้ง `vod_remote_upstream_location` จะเปลี่ยนพฤติกรรมพาธสัมพัทธ์ด้วย
- เมื่อปิด `allow_any_url` พาธย่อไปยังเซิร์ฟเวอร์สาธารณะรับ HTTP 80 และ HTTPS 443 โดยไม่ส่งต่อ header ยืนยันตัวตนของ mapping API และไม่ตาม redirect อัตโนมัติ เก็บ query ของ URL ต้นทางไว้ครบ ใช้เฉพาะ mapping ที่เชื่อถือได้เนื่องจากรูปแบบ URL เต็มและ path ไฟล์ยังใช้กฎเดิม
- ถ้า log แสดง `media\\http` แสดงว่าตัวรันเก่ายังอ่านพาธเป็นไฟล์ในเครื่อง ตรวจชื่อโปรแกรมที่ใช้งานและเริ่มตัวรันใหม่ หากได้ `upstream returned HTTP 403` ให้ตรวจสิทธิ์เข้าถึงวิดีโอที่ต้นทาง

ถ้าเป็นไฟล์แยกภาพและเสียง ให้เปิด `master.m3u8` เพื่อตรวจแทร็กที่มีอยู่ก่อน เช่น `index-v1.m3u8` สำหรับภาพอย่างเดียว ส่วนเสียงแยกให้ระบุเป็นอีก sequence ใน JSON

## ปรับความเร็ว HLS และอายุแคชเป็นวินาที

ตัวอย่างสำหรับติดตั้งจากซอร์ส โดยให้ไฟล์ JSON ใน `../mappings` มาจากผู้ดูแลที่เชื่อถือได้เท่านั้น แก้ location เดิมใต้ `locations` ใน `.build/config.json` หากใช้ชุด release ที่แตกไฟล์แล้วให้เปลี่ยน `mapping_url` เป็น `./mappings`

```json
{
  "location": "/mapped/",
  "vod_mode": "mapped",
  "mapping_url": "../mappings",
  "vod_metadata_cache": 268435456,
  "vod_segment_duration": 4000,
  "vod_align_segments_to_key_frames": true,
  "vod_manifest_segment_durations_mode": "accurate",
  "metadata_cache_ttl_seconds": 31536000,
  "source_revalidate_seconds": 60,
  "mapping": {
    "allow_any_url": true
  }
}
```

| ค่า | ผลของตัวอย่าง |
|---|---|
| `vod_metadata_cache` | เก็บดัชนีใน RAM รวม 256 MiB ต่อ location เมื่อเต็มจะลบรายการที่ไม่ได้อ่านนานที่สุดก่อน (LRU) รายการเดียวที่ใหญ่กว่าเพดานจะไม่ถูกเก็บ |
| `metadata_cache_ttl_seconds` | 31536000 วินาทีเท่ากับ 365 วันนับจากการใช้ครั้งล่าสุด อายุเริ่มใหม่ทุกครั้งที่ใช้ หากตั้ง 0 จะไม่มีการหมดอายุตามเวลา เหลือการจำกัดความจุด้วย LRU ค่าเริ่มต้นหากละไว้คือ 21600 วินาที (6 ชั่วโมง) |
| `source_revalidate_seconds` | ใช้ผลตรวจ HTTP Range แรกซ้ำได้ไม่เกิน 60 วินาที คำขอแรกหลังครบกำหนดจะตรวจใหม่ เมื่อใช้แคชจะไม่เลื่อนกำหนดตรวจ ค่าเริ่มต้น 0 ตรวจทุกครั้ง |

Go-VOD สร้าง Segment เมื่อได้รับคำขอแต่ละครั้ง รวมถึง `init.mp4` และช่วงคำบรรยาย ไม่มีการเก็บ Segment ไว้ใช้ข้ามคำขอใน RAM หรือดิสก์ และไม่มีการโหลด Segment ถัดไปล่วงหน้า แคช Metadata, Mapping และ Playlist ยังใช้ได้ตามเดิม ส่วนเบราว์เซอร์และ CDN ใช้นโยบาย HTTP ของตัวเอง เมื่อคำขอมาถึง Go-VOD ซ้ำ โปรแกรมต้องอ่านข้อมูลภาพหรือเสียงจากต้นทางอีกครั้ง

หากนำไฟล์ตั้งค่าเก่ามาใช้ ให้ลบ `prefetch_segments`, `segment_disk_cache_dir`, `segment_disk_cache_bytes` และ `segment_disk_cache_ttl_seconds` ทั้งระดับบนสุดและใน `locations` ก่อนตรวจด้วย `--check` โปรแกรมไม่เปิดหรือลบแคชเก่าบนดิสก์

ดัชนีใน RAM จะหายเมื่อปิดโปรแกรม การเปลี่ยนไฟล์ที่ URL เดิมอาจยังเห็นข้อมูลเก่าได้ถึงช่วงเวลาตรวจต้นทาง ส่วนคำขอที่ต้องอ่านข้อมูลใหม่จะส่งตัวตรวจสอบเวอร์ชันให้ต้นทางเสมอ เมื่อเปลี่ยนเนื้อหาให้เปลี่ยน ETag หรือ Last-Modified ที่ต้นทางด้วย

การเก็บผลตรวจต้นทางใช้เฉพาะ HLS VOD ที่อ่านจากไฟล์ mapping ในเครื่องและ URL ต้นทางแบบคงที่ผ่านตัวอ่าน HTTP ที่แยกสิทธิ์ เช่น `/http/host/file.mp4` ต้นทางต้องส่ง ETag แบบ strong หรือ Last-Modified และอนุญาตให้แคชได้ ระบบหลีกเลี่ยงการเปิดใช้แคชเสริมกับ live, mapping API, URL ที่มี query, คำขอ `?url=`, DRM API และ mapping ที่กำหนด `"cache":false` เมื่อข้อมูลของ segment อยู่ใกล้กัน จะขอ HTTP Range รวมตามตำแหน่งจริงสูงสุด 4 MiB ในหนึ่งคำขอต่อไฟล์

### ทำไม EXTINF ไม่เท่ากัน

`vod_segment_duration` ระบุเป้าหมายเป็นมิลลิวินาที โหมด `estimate` ประกาศเวลาโดยประมาณ เช่น 4.000 วินาที ส่วน `accurate` ใช้เวลาของเฟรมจริงและปัดเวลาสะสมที่ขอบช่วงถึงมิลลิวินาที เมื่อเปิด `vod_align_segments_to_key_frames` ขอบภาพจะเลื่อนไปยังคีย์เฟรมถัดไป จึงอาจพบ 4.004, 3.962 หรือ 5.005 วินาที ขึ้นกับการเข้ารหัสต้นฉบับ เสียงแยกใช้ขอบเฟรมเสียงเอง

หากคีย์เฟรมอยู่ห่างกัน บางหมายเลขอาจถูกข้าม เช่น `seg-4.ts` ตามด้วย `seg-6.ts` ใช้ URL ตาม playlist เสมอ การเปลี่ยนนโยบายนี้ต้องให้ Player โหลด playlist ใหม่และระวัง CDN ที่ยังเก็บ segment รุ่นเดิม

ตรวจการตั้งค่าด้วย `go-vod.exe --check` แล้วเริ่มโปรแกรมใหม่ ตรวจผลที่ `/vod_status?format=prom` การขอ Segment เดิมซ้ำจะไม่เพิ่มยอดเก็บหรือยอดอ่านสำเร็จของ `response_cache` ส่วนคำขอ Playlist ยังเพิ่มยอดได้ และ `metadata_cache` ยังใช้ดัชนีเดิมได้

## URL สำหรับเล่นและเลือกแทร็ก

ตัวอย่างต่อไปนี้ใช้ local mode และมีไฟล์ `movie.mp4` ใต้ `media_root` เมื่อใช้ location `/mapped/` ให้เติม `/mapped` หน้าทุก path ในตาราง และเปลี่ยนชื่อ source เป็น `movie.json`

| งาน | Path |
|---|---|
| HLS master | `/hls/movie.mp4/master.m3u8` |
| HLS วิดีโอและเสียงแทร็กแรก | `/hls/movie.mp4/index-v1-a1.m3u8` |
| HLS เฉพาะเสียงแทร็กแรก | `/hls/movie.mp4/index-a1.m3u8` |
| HLS เฉพาะวิดีโอแทร็กแรก | `/hls/movie.mp4/index-v1.m3u8` |
| DASH | `/dash/movie.mp4/manifest.mpd` |
| HDS | `/hds/movie.mp4/manifest.f4m` |
| MSS | `/mss/movie.mp4/manifest` |
| Progressive MP4 พร้อม Range | `/pd/movie.mp4` หรือ `/mp4/movie.mp4` |

ให้ player ตาม URL ของ segment ที่อยู่ใน manifest ไม่ควรสร้างหมายเลข segment เอง เพราะการ align keyframe อาจทำให้เลขข้าม เช่น 1, 3, 5

`v1` และ `a1` คือแทร็กวิดีโอและเสียงหมายเลขหนึ่ง ส่วน `f1`, `f2` เลือก sequence ตามลำดับเดิมใน mapping เช่น `/hls/movie.json/index-f2-a1.m3u8` สำหรับเสียงใน sequence ที่สอง ตัวเลือก filename `sID` ใช้เลือก **sequence ID** ไม่ใช่ subtitle track

### ไฟล์เสียงล้วน

ถ้ามี `audio.m4a` ที่บรรจุเสียง AAC ใช้:

```text
http://127.0.0.1:8889/hls/audio.m4a/master.m3u8
http://127.0.0.1:8889/hls/audio.m4a/index-a1.m3u8
```

ไม่จำเป็นต้องสร้างแทร็กภาพเปล่า และสามารถขอเฉพาะเสียงจากไฟล์ที่มีทั้งภาพและเสียงด้วย `index-a1.m3u8` เช่นกัน

### วิดีโอกับเสียงอยู่คนละไฟล์

สร้าง mapping `mappings/separate.json` โดยใช้คนละ sequence:

```json
{
  "sequences": [
    {
      "clips": [
        {"type": "source", "path": "video.mp4", "tracks": "v1"}
      ]
    },
    {
      "language": "tha",
      "label": "เสียงไทย",
      "default": true,
      "clips": [
        {"type": "source", "path": "audio.m4a", "tracks": "a1"}
      ]
    }
  ]
}
```

เปิด `/mapped/hls/separate.json/master.m3u8` เพื่อให้ master เชื่อม video playlist กับ audio rendition แยกกัน ไม่ต้องรวมไฟล์ก่อน และไม่ควรใช้ `index-v1-a1` แทน master ของชุดนี้ เสียงกับภาพต้องมี timeline ที่ตั้งใจให้ตรงกัน Go ไม่ได้วิเคราะห์เนื้อหาแล้วปรับ lip-sync ให้เอง

ถ้าต้นฉบับรวมภาพและเสียงอยู่แล้ว แต่ต้องการให้ HLS ออกเป็นคนละ playlist ตั้ง `hls_force_unmuxed: true` ใน config แล้วเปิด master playlist

### Subtitle

ใน mapped mode เพิ่ม sequence สำหรับ subtitle เช่น object นี้ภายใน array `sequences`:

```json
{
  "language": "tha",
  "label": "คำบรรยายไทย",
  "clips": [
    {"type": "source", "path": "captions.th.srt"}
  ]
}
```

ใช้ master เพื่อให้ player พบ subtitle rendition HLS ส่ง subtitle เป็น WebVTT ส่วน DASH เลือกรูปแบบด้วย `dash_subtitle_format` เป็น `webvtt` หรือ `smpte-tt` ดูข้อจำกัดรูปแบบและการทดสอบใน [compatibility](compatibility.md)

## Mapping ขั้นสูง

`sequences` เป็นชุดแทร็กหรือ rendition ที่เล่นบน timeline ร่วมกัน ส่วน `clips` ภายใน sequence เดียวเรียง **ต่อกันตามเวลา** ถ้ามีหลายคลิปต้องมี `durations` หน่วยมิลลิวินาทีและจำนวนตรงกับ clips ของทุก sequence

ตัวอย่างต่อช่วงแรก 5 วินาทีของสองไฟล์:

```json
{
  "durations": [5000, 5000],
  "discontinuity": true,
  "sequences": [
    {
      "clips": [
        {"type": "source", "path": "part1.mp4"},
        {"type": "source", "path": "part2.mp4"}
      ]
    }
  ]
}
```

สำหรับคลิปที่ codec/timing เปลี่ยน อย่าบังคับ `continuous_timestamps: true` โดยไม่ตรวจความเข้ากันได้ เพราะค่านี้มีผลเหนือการใช้ discontinuity ของ mapping

| งาน | Field ที่เกี่ยวข้อง |
|---|---|
| ตัดช่วงจาก source | `clipFrom`, `clipTo` บน source clip หน่วยมิลลิวินาที |
| เสียงเงียบ | clip ชนิด `silence` พร้อม duration จาก timeline |
| เปลี่ยนอัตราเล่น | `rateFilter` มี `rate` และ `source` ช่วง 0.5–2.0 ทศนิยมไม่เกินสองตำแหน่ง |
| เพิ่มหรือลดเสียง | `gainFilter` มี `gain` และ `source` โดย 1.0 เท่าเดิม, 0.5 ลดแอมพลิจูดครึ่งหนึ่ง ไม่ใช่หน่วย dB |
| ผสมเสียง | `mixFilter` มี `sources` |
| Dynamic clips | clip `dynamic` และ `id` ร่วมกับ `dynamic_mapping_url` |
| Simulated live หรือ event | `playlistType`, `firstClipTime` หรือ `clipTimes`, `durations` และช่วง live window |

ตัวอย่างลดเสียง ใช้แทน mapping ของไฟล์เสียง และต้องเปิด `transforms: true`:

```json
{
  "sequences": [
    {
      "clips": [
        {
          "type": "gainFilter",
          "gain": 0.5,
          "source": {"type": "source", "path": "audio.m4a"}
        }
      ]
    }
  ]
}
```

Simulated live เผยแพร่ timeline ของไฟล์ตามนาฬิกา ไม่ใช่การรับ RTMP/live input ใช้ `firstClipTime` เป็น Unix time หน่วยมิลลิวินาทีของเวลาเริ่มจริง หากใช้ `discontinuity: false` ให้กำหนด `segmentBaseTime` ด้วย การนำ JSON ที่มีเวลาเก่ามาใช้ตรง ๆ อาจทำให้หน้าต่าง live ไม่มี segment ให้เล่น

## FFmpeg สำหรับภาพและเสียง

ติดตั้ง FFmpeg แยก แล้วรวมค่าต่อไปนี้ใน config ที่ใช้อยู่ ตัวอย่างนี้เป็น path Windows:

```json
{
  "transforms": true,
  "ffmpeg_path": "C:/ffmpeg/bin/ffmpeg.exe",
  "aac_encoder": "aac",
  "transform_workers": 2,
  "transform_timeout_seconds": 120
}
```

นี่เป็นชุดค่าที่ให้ **รวมใน config เดิม** ไม่ใช่คำสั่งให้ลบ mode หรือ media root เดิม บน Linux/macOS ตั้ง `ffmpeg_path` เป็น executable ที่ติดตั้งจริง หรือ `ffmpeg` หากอยู่ใน PATH ของ service

รัน `--check` อีกครั้ง โปรแกรมตรวจ encoders, filters, demuxers และ muxers ที่ต้องใช้ การเปิด transforms จะตรวจ dependency ตอน startup ด้วย จึงไม่ปิดฟีเจอร์เงียบ ๆ เมื่อ FFmpeg ไม่ครบ

| งาน | ตัวอย่าง Path |
|---|---|
| ภาพที่เวลา 1 วินาที กว้าง 320 px | `/thumb/movie.mp4/thumb-1000-w320.jpg` |
| ตาราง sprite หน้าแรก | `/sprite/movie.mp4/sprite-1.jpg` |
| WebVTT บอกตำแหน่งใน sprite | `/sprite/movie.mp4/sprite.vtt` |
| ระดับเสียงตามช่วงเวลา | `/volume_map/movie.mp4/volume_map.csv` |

Sprite เริ่มหน้า **1** ค่าเริ่มต้น 6×6 ช่อง ห่างช่องละ 1 วินาที และจัดขนาดหน้าสุดท้ายตามจำนวนภาพที่เหลือ เปลี่ยนได้ด้วย `sprite_columns`, `sprite_rows`, `sprite_interval_ms`, `sprite_tile_width`, `sprite_tile_height` หากมีบริการสร้างไฟล์ sprite ล่วงหน้าอยู่แล้ว สามารถใช้เส้นทางเดิมแยกต่างหากได้

Volume map คำนวณจากเฟรมเสียงที่ decode แล้ว ไม่ได้ใช้ `volumedetect` แทน ช่วงเริ่มต้นเป็น 1,000 ms เปลี่ยนด้วย `volume_interval_ms`

`aac_encoder` ค่าเริ่มต้นคือ `aac` หากต้องการ `libfdk_aac` ต้องเป็น FFmpeg build ที่มี encoder นั้นจริง ผล JPEG/AAC อาจต่างกันตามเวอร์ชัน encoder แม้เวลาและเนื้อหาที่ได้ถูกต้อง

## Encryption และ DRM

มีเส้นทาง AES-128, SAMPLE-AES, CENC/CBCS และ DRM metadata ตาม protocol ที่รองรับ การเลือก codec, container และ player ต้องสอดคล้องกัน ไม่ใช่ทุกชุดตัวเลือกจะใช้ได้กับทุก protocol

ตัวเลือกที่เกี่ยวข้องคือ `encryption_method`, `secret_key`, `encryption_iv_seed`, `encryption_key_uri`, `drm_url`, `drm_single_key`, `drm_cache_ttl_seconds` และ `clear_lead_segments` ดูรายละเอียด IV และ per-sequence keys ใน [configuration](configuration.md)

`secret_key` สำหรับ HLS เป็นข้อมูลตั้งต้นของการ derive key แบบเดิม ไม่ใช่ raw AES key ที่เขียนเป็น hex ให้ใช้ `VOD_SECRET_KEY` หรือ environment ของ service สำหรับ secret จริง ส่วน `drm_url` ติดต่อ key/metadata service เดิมของคุณ **Go ไม่ได้สร้าง license server** และยังไม่มีผลทดสอบ license acquisition กับ DRM player จริงครบทุกระบบ

## ไฟล์ยาวและการเล่นบน iOS

ค่าเริ่มต้นใช้ `vod_segment_duration` 10000, `last_short`, `estimate`, `auto`, เปิด I-frame playlist และอ่าน edit list ตามต้นทาง ถ้ามีปัญหาภาพแตกเฉพาะจุด ให้ทดสอบ `"vod_align_segments_to_key_frames":true` และ `"vod_manifest_segment_durations_mode":"accurate"` กับไฟล์เดียวกันก่อนเปลี่ยนทั้งระบบ การแบ่ง segment ใหม่ไม่ซ่อมเฟรมต้นทางที่เสีย

สำหรับไฟล์ยาว ให้นับ sample ทุก track รวมกันก่อนเลือก track ค่าเริ่มต้นจำกัด 1,048,576 samples และงบดัชนี 512 MiB ต่อไฟล์ ตัวอย่างปรับเพดานสำหรับต้นทางที่มีประมาณ 4 ล้าน sample ต่อไฟล์ใน location ที่กำหนด

```json
{"location":"/long/","vod_mode":"local","alias":"./media","vod_max_frame_count":5000000,"max_index_bytes":1073741824}
```

งบดัชนีใช้ 192 ไบต์ต่อ sample ในการตรวจเพดาน แต่ RAM จริงรวมสำเนา sample, cache และคำขอพร้อมกันด้วย ดู [ข้อจำกัดและการวิเคราะห์อาการภาพเขียว](troubleshooting.th.md) และ [ผลทดสอบ 10 ชั่วโมง 15 นาที](results/long-playback.json)

## HTTPS และการเปิดให้ผู้อื่นดู

ค่าเริ่มต้นรับเฉพาะเครื่องนี้ ถ้าต้องการให้โทรศัพท์ใน LAN เปิดได้ ให้ระบุ IP ของเครื่องที่รันใน `listen` แล้วใช้ IP นั้นแทน `127.0.0.1` บนโทรศัพท์ ตรวจ firewall และสิทธิ์ก่อนเปิดพอร์ต ถ้าต้องใช้ HTTPS ให้ระบุ `tls_cert_file` และ `tls_key_file` เป็นไฟล์ PEM ทั้งคู่ แล้วใช้ `https://` ที่พอร์ตเดิม การตั้งค่า `cors_origin` ใช้เมื่อเว็บ player อยู่คนละ origin

ก่อนให้บริการสาธารณะ ปิด `allow_direct_url` ถ้าไม่มีการควบคุมสิทธิ์ ลบเส้นทางที่ไม่ใช้ และจำกัดผู้ที่เข้าถึง `vod_status` เพราะมีคำสั่ง reset สถิติ การออกใบรับรอง การตรวจสิทธิ์ผู้ชม และ rate limit ต้องจัดการแยกต่างหาก

## รองรับลิงก์เก่าแบบเลือกเปิด

ค่าเริ่มต้นไม่มี rewrite ชื่อไฟล์แบบ VdoHide ถ้าต้องการให้ `/legacy/sample/video.m3u8` และ `/legacy/sample/v-1.jpeg` ใช้ mapping `sample.json` ให้เพิ่ม object นี้ใน `locations`

```json
{"location":"/legacy/","vod_mode":"mapped","mapping_url":"./mappings","friendly_urls":true}
```

`v-N.jpeg` ใช้เฉพาะ MPEG-TS ที่รวม `v1-a1` และจะส่ง `video/mp2t` ส่วน fMP4, เสียงแยก และ subtitle ให้ตาม URL ใน `master.m3u8` โดยตรง หากต้องการให้เริ่มที่ `/sample/video.m3u8` ให้ใช้ location `/` และระวังว่าจะรับทุก path ที่ไม่มี prefix เฉพาะกว่า

## ย้ายจาก C หรือย้อนกลับ

ทดสอบบนพอร์ตว่างก่อน เช่น `127.0.0.1:8890` ใช้ URL และ mapping เดิมทดสอบการเลือกเสียง เลื่อนเวลา และ DRM ให้ครบ เมื่อพร้อมจึงหยุด listener เดิมและเปลี่ยน `listen` ในไฟล์นี้ให้ใช้พอร์ตเดิม ถ้าต้องย้อนกลับให้หยุด Go แล้วเปิด listener เดิมพร้อม config เดิม โปรแกรมไม่แก้บริการอื่นอัตโนมัติ

## รันเป็น service บน Linux

ดู [คู่มือติดตั้ง อัปเดตและถอนการติดตั้ง](../install.txt) ใช้ Linux กับ systemd, Bash, Python 3, curl, coreutils และ util-linux ถ้ามีไฟล์จาก Release ให้แตก archive ลงโฟลเดอร์ใหม่แล้วรันจากที่นั่น

```sh
sudo bash ./install.sh --binary ./go-vod
sudo systemctl status go-vod --no-pager
curl -fsS http://127.0.0.1:8889/healthz
sudo journalctl -u go-vod -n 100 --no-pager
```

ถ้าใช้ Release สาธารณะที่มีไฟล์ `linux`, `linux-arm64`, `config.json` และ `SHA256SUMS` ให้ใช้ `sudo bash ./install.sh` เพื่อดาวน์โหลดรุ่นล่าสุด หรือเพิ่ม `--version v0.2.3` เพื่อเลือก tag ที่เผยแพร่แล้ว ตัวติดตั้งตรวจไฟล์และสถาปัตยกรรมก่อนเริ่มอัปเดต

ระบบสร้างผู้ใช้ `go-vod` ตรวจ `--check` ด้วยบัญชีนี้ แล้วเริ่ม service และตั้งให้เปิดเมื่อบูต การอัปเดตเก็บ `/opt/go-vod/config.json` เดิมไว้ เว้นแต่ระบุ `--config` หรือสั่งแก้ค่าผ่านตัวเลือก เช่น `--port` หากเริ่มรุ่นใหม่หรือเช็ก `/healthz` ไม่ผ่าน ตัวติดตั้งจะพยายามคืนไฟล์ชุดเดิม

วางไฟล์สื่อที่ `/opt/go-vod/media` และ JSON ที่ `/opt/go-vod/mappings` ให้บัญชี service อ่านได้ และให้เฉพาะผู้ดูแลเขียนไฟล์ mapping เพราะตัวอย่างเปิด `mapping.allow_any_url` ไว้ พอร์ตเริ่มต้นคือ `127.0.0.1:8889` การใช้ `--public` จะนำ `/remote/` แบบรับ URL อิสระของตัวอย่างออกและปิด `/vod_status` ก่อนเปิดทุก IPv4 ให้จำกัดการเข้าถึงที่เครือข่ายตามสิทธิ์ของผู้ชม

สำหรับ log ให้เว้น `log_path` ว่างแล้วอ่านด้วย `journalctl` หรือกำหนดพาธที่ผู้ใช้ `go-vod` เขียนได้ ตัวติดตั้งไม่ติดตั้ง FFmpeg และไม่คัดลอก `.env` ให้เอง ถ้ามี `LISTEN` หรือ `PORT` ใน `/opt/go-vod/.env` ให้ย้ายค่ามาที่ `listen` ใน JSON ก่อนติดตั้ง

หลังแก้ `/opt/go-vod/config.json` ให้ตรวจแล้ว restart:

```sh
cd /opt/go-vod
sudo -u go-vod /opt/go-vod/go-vod --config /opt/go-vod/config.json --check
sudo systemctl restart go-vod
```

คำสั่ง `sudo -u` ข้างต้นไม่ได้โหลด `Environment` หรือ `EnvironmentFile` ของ systemd ให้อัตโนมัติ หาก service ใช้ตัวแปรเพิ่มเติม ต้องจัดให้คำสั่งตรวจได้รับค่าเดียวกันด้วย มิฉะนั้นผลตรวจอาจเป็นคนละ configuration

บน Windows และ macOS ใช้ foreground ได้ตามตัวอย่าง หรือกำหนด Task Scheduler/launchd ให้เรียก executable พร้อม `--config` และ working directory ที่ชัดเจน แพ็กเกจนี้ไม่ได้ลงทะเบียน Windows service หรือ launchd ให้อัตโนมัติ

## ดูสถานะและ log

| Endpoint | ผลที่ได้ |
|---|---|
| `/healthz` | ตอบสถานะการทำงานของ HTTP service ไม่ได้ตรวจ upstream ทั้งระบบ |
| `/vod_status` | XML ของ cache และ counters |
| `/vod_status?format=prom` | Prometheus metrics |

Log เป็น JSON ใช้ `log_level: "info"` ดูคำขอแพ็กทั่วไปและเวลาที่ใช้ หรือ `warn` ลด log ของคำขอที่สำเร็จ `log_path` ว่างหมายถึงใช้ output ของ process ตรวจ FFmpeg failures, upstream errors และ cache statistics ร่วมกันเมื่อมีปัญหา Progressive/fallback มี counters แต่ไม่ได้ปล่อย successful-request log แบบเดียวกับ buffered packaging

Cache metadata, mapping และ response แยกกัน และมีงบเพิ่มเติมสำหรับ DRM/dynamic/live บางชนิด `cache_bytes` จึงไม่ใช่เพดาน RAM รวมของ process โดยเฉพาะไฟล์ยาวจะมี sample index และสำเนาระหว่างประมวลผลนอก cache ดูสูตรและข้อจำกัดในคู่มือตรวจปัญหา

## Build จากซอร์ส

ใช้ Go 1.25.5 ขึ้นไป จากโฟลเดอร์โปรเจกต์สั่ง `go test ./...` และ `go vet ./...` แล้วรัน `go run scripts/build.go` หรือ `build.bat` บน Windows และ `sh scripts/build.sh` บน Unix ตัวรันของเครื่องนี้จะอยู่ที่ `.build/go-vod.exe` บน Windows หรือ `.build/go-vod` บน Linux และ macOS ส่วนแพ็กเกจทั้งหกระบบอยู่ใน `.build/release` พร้อม `SHA256SUMS` ระบบลบไบนารีชั่วคราวหลัง build และสร้าง `.build/config.json` ข้างตัวรันเฉพาะเมื่อไฟล์นี้ยังไม่มีอยู่ ตัว build ใช้ `configs/standalone.example.json` เป็น `config.json` ในแพ็กเกจ และไม่รวม config ส่วนตัวหรือ `.env` จริง

ดู [คำสั่ง JSON](json-directives.md) · [ตารางเทียบ C ทั้ง 124 รายการ](directives.md) · [รายงานทดสอบ](verification.md) · [ความต่างจาก fork](fork-fixes.md)
