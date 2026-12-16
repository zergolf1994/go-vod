# ใช้ชื่อคำสั่ง nginx-vod-module ใน JSON

Go VOD เปิดพอร์ต HTTP เองได้โดยไม่ต้องติดตั้ง NGINX หากต้องการ HTTPS ให้ระบุ `tls_cert_file` และ `tls_key_file` เป็นคู่ในบล็อกหลัก ใช้ JSON ไฟล์เดียวกำหนดหลาย `location` แต่ละรายการมีแหล่งไฟล์และโปรโตคอลของตัวเอง ตรวจสอบการจำกัดสิทธิ์ผู้ชมและการควบคุมจำนวนคำขอแยกก่อนเปิดให้เข้าถึงจากภายนอก

ดู [ตารางเทียบคำสั่ง C กับ Go](directives.md) สำหรับรายละเอียด ชื่อคำสั่ง C ที่รับได้ใน JSON มี 123 จาก 124 ชื่อ โดย 108 ชื่อแปลงเป็นฟิลด์ Go, 14 ชื่อใช้เป็นคีย์ตรง และ `vod_drm_enabled` ตรวจเงื่อนไขตาม URL ของ บริการกุญแจ ส่วน `vod_max_frames_size` ใช้กับตัวอ่าน Matroska ที่ C ไม่ได้เปิดใช้

## ตัวอย่าง Remote

```json
{
  "listen": "127.0.0.1:8890",
  "vod_mode": "remote",
  "vod_upstream_location": "http://127.0.0.1:8896/api/files",
  "vod_segment_duration": 4000,
  "vod_bootstrap_segment_durations": [1000, 2000],
  "vod_align_segments_to_key_frames": "on",
  "vod_force_continuous_timestamps": true,
  "vod_hls_output_iframes_playlist": "off",
  "vod_hls_container_format": "fmp4"
}
```

หากต้นทางอยู่ที่ `http://127.0.0.1:8896/api/files/FILE_ID/stream` ให้เปิด `http://127.0.0.1:8890/hls/FILE_ID/stream/master.m3u8` โดยแทน `FILE_ID` ด้วยรหัสจริง ตัวอย่างนี้ใช้ fMP4 เพื่อเก็บเสียง HE-AAC เดิมไว้ ต้นทางต้องตอบ HTTP Range ได้

## กติกาของค่า

- ใช้ไวยากรณ์ JSON ชื่อคีย์และข้อความอยู่ในเครื่องหมายคำพูดคู่ ไม่ต้องเติมเครื่องหมายจบคำสั่งแบบ nginx
- สวิตช์ของคำสั่ง `vod_*` ที่แปลงได้ใช้ `true`, `false`, `"on"` หรือ `"off"` ตัวเลือกข้อความอย่าง `vod_proxy_header_value` คงค่า `"on"` หรือ `"off"` เป็นข้อความ
- ระยะเวลา segment, live window, GOP, sprite และ volume map ใช้จำนวนเต็มมิลลิวินาที เช่น `4000` สำหรับ 4 วินาที `vod_bootstrap_segment_durations` รับตัวเลขเดียวหรือรายการตัวเลขตามลำดับ
- ขนาดและงบแคชใช้จำนวนเต็มไบต์ เช่น `"vod_metadata_cache": 67108864` เท่ากับ 64 MiB งบแคชเป็นของแต่ละ location ในโปรเซส ให้กำหนดอายุด้วยตัวเลือก TTL ของ Go แยกต่างหาก ค่าลักษณะ `"metadata 64m"` และ `"128m"` ใช้ไม่ได้
- แต่ละตัวเลือกกำหนดได้ครั้งเดียวต่อบล็อก เลือกระหว่าง `vod_segment_duration` กับ `segment_duration_ms` แม้ค่าจะเท่ากัน การกำหนดคำสั่งที่ไม่รู้จักหรือการใช้ชื่อซ้ำกับคีย์ปลายทางจะทำให้การตรวจ config ล้มเหลว
- ชื่อไฟล์ใน `vod_hls_master_file_name_prefix` หรือ `vod_hls_segment_file_name_prefix` เป็นส่วนชื่อก่อน selector และนามสกุล เช่น `playlist` จะสร้าง `playlist.m3u8` ตัวเลือกตั้งชื่อใช้ได้ทั้งตอนรับคำขอและสร้างลิงก์ใน manifest
- ตัวเลือกวิดีโอพิเศษอย่าง `vod_thumb_accurate_positioning` และ `vod_sprite_cols` ปรับค่าการประมวลผล หากต้องการสร้างภาพให้เปิด `transforms` และติดตั้ง FFmpeg ด้วย
- `vod_status` ตั้ง path สถิติได้ที่ระดับหลัก ใส่ `""` เพื่อปิด

## ต้นทางและ Mapping

`vod_upstream_location` ต้องใช้ร่วมกับ `vod_mode` หรือ `mode` ที่ระบุว่า `remote` หรือ `mapped` ใช้ HTTP(S) URL เต็มแทน location ภายในของ nginx เช่น `/json` หรือ `/media_proxy` URL ของ upstream ต้องไม่มีชื่อผู้ใช้ รหัสผ่าน หรือส่วน fragment

| ตัวเลือก | ปลายทางใน Go | วิธีใช้งาน |
|---|---|---|
| `vod_upstream_location` ในโหมด remote | `remote_url` | ฐาน URL ของไฟล์สื่อ |
| `vod_upstream_location` ในโหมด mapped | `mapping_url` | ฐาน URL ของ API ต่อท้ายด้วยชื่อ mapping จากคำขอ |
| `vod_remote_upstream_location` | `remote_url` | ฐาน URL ของไฟล์เมื่อ mapping คืน path แบบสัมพัทธ์ |
| `vod_media_set_map_uri` | `mapping.url` | URL เต็มพร้อมตัวแปรอย่าง `$vod_suburi` ใช้แทนการต่อชื่อเข้ากับฐาน URL |
| `vod_media_set_override_json` | `mapping.override` | ใช้ JSON object โดยตรง |
| `vod_dynamic_mapping_cache` | `mapping.dynamic_cache_bytes` | หากต้องการเก็บผล ให้กำหนด `mapping.dynamic_ttl_seconds` มากกว่าศูนย์ด้วย |

ตัวอย่างนี้ร้องขอ `/hls/test.json/master.m3u8` แล้วเรียก mapping ที่ `http://127.0.0.1:8888/test.json` ถ้า API คืน path ของไฟล์บนดิสก์ ให้ตั้ง `media_root` ให้ตรงตำแหน่งสื่อที่ Go อ่านได้

```json
{
  "vod_mode": "mapped",
  "vod_upstream_location": "http://127.0.0.1:8888",
  "media_root": "/home/files",
  "vod_hls_absolute_index_urls": "off",
  "vod_hls_segment_file_name_prefix": "chunk",
  "vod_clip_from_param_name": "from",
  "vod_clip_to_param_name": "to",
  "vod_media_set_override_json": {"cache": true}
}
```

เมื่อตั้งชื่อซ้อนใน `urls` และ `mapping` ร่วมกับชื่อ `vod_*` จะเก็บตัวเลือกที่คนละคีย์ไว้ เช่น ตั้ง `vod_clip_from_param_name` ร่วมกับ `urls.parameters.clipTo` ได้ แต่ใช้ร่วมกับ `urls.parameters.clipFrom` ในบล็อกเดียวกันไม่ได้

## HTTP และการจัดสรรทรัพยากร

ตัวอย่างนี้ใช้ร่วมกับการตั้งค่าแหล่งไฟล์เดิมได้

```json
{
  "vod_status": "/vod_status",
  "vod_performance_counters": "media",
  "vod_initial_read_size": 4096,
  "vod_cache_buffer_size": 262144,
  "vod_output_buffer_pool": {"size": 65536, "count": 16},
  "vod_open_file_thread_pool": 8,
  "vod_expires": "1h30m",
  "vod_expires_live": 5,
  "vod_expires_live_time_dependent": 1,
  "vod_last_modified": "Sun, 19 Nov 2000 08:52:00 GMT",
  "vod_last_modified_types": "*"
}
```

- การอ่าน HTTP Range ใช้ `vod_initial_read_size` กับช่วงแรกและ `vod_cache_buffer_size` กับบล็อกถัดไป ทั้งสองค่ารับ 1 ไบต์ถึง 4 MiB ไฟล์ในเครื่องอ่านแบบ ReaderAt โดยตรง เมื่อบล็อกมีขนาดตั้งแต่ 256 KiB และต้นทางมีตัวระบุเวอร์ชัน การอ่านต่อเนื่องขนาดใหญ่อาจรวมช่วงเป็นคำขอละอย่างน้อย 1 MiB ยกเว้นช่วงท้าย และอ่านพร้อมกันได้สูงสุด 4 คำขอต่อ reader
- `vod_output_buffer_pool` นำบัฟเฟอร์เขียน HTTP กลับมาใช้ซ้ำ ขนาดรวมไม่เกิน 64 MiB ต่อ location ถ้าบัฟเฟอร์ไม่พอจะใช้การคัดลอกปกติ กำหนดทั้งสองค่าเป็นศูนย์เพื่อปิด
- `vod_open_file_thread_pool` รับจำนวนการเปิดไฟล์พร้อมกัน 0 ถึง 4096 โดย 0 คือไม่จำกัด ตัวเลือกนี้ไม่กำหนดจำนวน file handle ที่ถือค้างไว้
- `vod_performance_counters` รวมเวลาของขั้นตอน `resolve` กับ `render` หน่วยไมโครวินาทีตามชื่อกลุ่มในโปรเซสเดียว ใช้ `off` เพื่อปิดกลุ่ม สถิติคำขอรวมยังทำงานอยู่
- `vod_expires` รับจำนวนวินาทีหรือข้อความระบุช่วงเวลา ตั้ง `vod_last_modified_types` คู่กับ `vod_last_modified` เพื่อเลือก MIME type ที่ต้องการส่งวันเวลาดังกล่าว ระวังการตั้งวันคงที่กับสื่อที่เปลี่ยนเนื้อหาบ่อย

## MPEG-TS และ CENC

- `vod_hls_mpegts_interleave_frames` ปิดตามค่าเริ่มต้น เมื่อเปิดจะจัดกลุ่มเฟรมเสียงต่อเนื่องใน PES และสลับส่งกับวิดีโอตาม DTS
- `vod_hls_mpegts_align_frames` เปิดตามค่าเริ่มต้น เมื่อปิดจะยอมให้เฟรมเสียงถัดไปใช้พื้นที่ว่างท้ายแพ็กเก็ต การแบ่งแพ็กเก็ตอาจต่างจาก C วิดีโอยังคงใช้ PES ต่อ sample
- `vod_hls_container_format` แบบ `auto` เลือก fMP4 ให้ HE-AAC ที่ระบุชนิด 5 หรือ 29 อย่างชัดเจน
- `vod_min_single_nalu_per_frame_segment` ใช้กับ AVC CENC ใน DASH และ MSS ค่าเริ่มต้นศูนย์ตรวจ NAL ตามปกติ ค่า `2` จะคำนวณข้อมูลเข้ารหัสจากขนาดตั้งแต่ segment ที่ 2 แล้วตรวจเมื่ออ่านจริง ถ้าเฟรมมีหลาย NAL จะหยุดส่ง segment นั้น

## Redirect

ใส่ `"vod_redirect_segments_url":"https://cdn.example.test$uri?source=$vod_suburi"` เพื่อส่ง HTTP 302 สำหรับ segment ที่มีอยู่ Go ตรวจต้นทางก่อน และส่ง notification ของ GET ก่อนตอบ redirect คำขอแบบ direct URL, playlist, init, key และ progressive MP4 ไม่ผ่านกฎนี้

ใช้ HTTP(S) ที่มีชื่อโฮสต์คงที่หรือ path ที่ขึ้นต้นด้วย `/` เดียว ต้องหลีกเลี่ยง redirect วน ความยาว Location สูงสุด 16 KiB ตัวแปร `$uri` คือ path สาธารณะ ส่วน `$request_uri` มี query เดิมด้วย จึงต้องระวังข้อมูลลับ ใช้ `$vod_suburi`, `$vod_set_id`, `$vod_sequence_id`, `$vod_sequence_index` และ `$vod_request_params` เพื่อระบุข้อมูลของสื่อได้

`$vod_dynamic_mapping` จะส่งเส้นทางที่แก้แล้วให้ผู้เล่น ใช้เมื่ออนุญาตให้เปิดเผยเท่านั้น รูปแบบย่อรองรับ concat ที่แก้เป็นเส้นทางจริงแล้ว ไม่รับ `-` ใน ID หรือ path และไม่รับ URL ที่มีข้อมูลยืนยันตัวตน query หรือ fragment หากไม่มี dynamic mapping จะได้ `none`

## DRM

หากมี URL เต็มของบริการกุญแจอยู่แล้ว ระบุเพียงชื่อเดียวจาก `drm_url`, `vod_drm_upstream_location` หรือ `vod_drm_request_uri` ได้เลย หากหลายเส้นทางใช้บริการเดียวกัน ให้ระบุ URL ฐานที่คงที่ใน `vod_drm_upstream_location` แล้วกำหนด `vod_drm_request_uri` เป็น path ที่ขึ้นต้นด้วย `/` หนึ่งตัว พร้อม query ได้

```json
{
  "vod_drm_enabled": "on",
  "vod_drm_upstream_location": "https://keys.example.test/api",
  "vod_drm_request_uri": "/key?source=$vod_suburi&sequence=$vod_sequence_id",
  "vod_drm_single_key": false,
  "locations": [
    {"location": "/movie/", "vod_drm_enabled": "on"},
    {"location": "/music/", "vod_drm_request_uri": "/audio?source=$vod_suburi"},
    {"location": "/preview/", "vod_drm_enabled": "off"}
  ]
}
```

- `/movie/` สืบทอด URL หลักที่ลงท้ายด้วย `/api/key` และ query ทั้งสองค่า
- `/music/` เปลี่ยนเฉพาะ URI จึงใช้ `/api/audio` พร้อม query ของตัวเอง โดยยังคง path ฐาน `/api` ไว้
- `/preview/` ล้าง URL ที่สืบทอด จึงไม่ติดต่อบริการ DRM

เมื่อใช้ค่าเป็นคู่ ให้ใส่ตัวแปรและ query ไว้ใน URI เท่านั้น ห้ามระบุ host ใหม่ใน URI เช่น `//other.example.test` และห้ามใช้ backslash หรือ `..` เป็นส่วนของ path รูปแบบนี้ใช้ URL ของ HTTP(S) โดยตรง ยังไม่รองรับชื่อ location ภายใน NGINX

ค่า `"on"` ต้องมี URL ในบล็อกนี้หรือสืบทอดจากบล็อกหลัก หากละสวิตช์ ระบบจะเปิด DRM เมื่อมี URL ที่ใช้งานได้ หากต้องการเก็บ URL ฐานสำหรับบล็อกลูกโดยปิด DRM ในบล็อกหลัก ให้ใช้ `"off"` กับ `vod_drm_upstream_location` เพียงอย่างเดียว การระบุ `drm_url` หรือ `vod_drm_request_uri` พร้อม `"off"` ในบล็อกเดียวกันจะเกิดข้อผิดพลาด ตัวแปรสภาพแวดล้อม `DRM_URL` มีลำดับเหนือ JSON ระดับหลัก แต่ค่า DRM ที่กำหนดโดยตรงใน location รวมถึงการปิดใช้งานจะมีผลเฉพาะเส้นทาง การเข้ารหัสแบบใช้ `secret_key` แยกจากการเรียกบริการ DRM

ก่อนเปิดใช้งานให้ตรวจด้วย `go-vod --config <ไฟล์.json> --check` และทดลองเรียก playlist จริงอีกครั้ง เพราะการตรวจ config ไม่ได้ติดต่อ upstream
