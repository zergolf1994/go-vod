# คู่มือแก้ปัญหา go-vod และระบบ C เดิม

เอกสารนี้อ้างอิงโค้ดใน workspace รุ่น 0.2.0-dev ใช้ประกอบ [คู่มือภาษาไทย](manual.th.md), [การตั้งค่า](configuration.md) และ [ผลตรวจสอบ](verification.md) ค่าในไฟล์ตัวอย่างหรือ installer เป็นข้อมูลจาก repository ไม่ใช่หลักฐานว่าเซิร์ฟเวอร์ที่ใช้งานจริงโหลดค่าเดียวกันอยู่

URL และชื่อไฟล์ในคำสั่งด้านล่างเป็นตัวอย่างสำหรับแทนค่าด้วยระบบที่ต้องการตรวจสอบ ยังไม่ได้ทดสอบกับลิงก์วิดีโอที่มีอาการจริง คำสั่งใช้ `curl.exe` สำหรับ PowerShell; บน Linux/macOS ใช้ `curl`

## 1. ภาพเขียว ภาพแตก หรือภาพสลับผิด แต่เสียงยังเล่นบน iPhone

อาการนี้ยังไม่มีสาเหตุที่ยืนยันได้จากไฟล์หรือ stream ที่มีปัญหา และยังไม่มีผลทดสอบยืนยันว่าเปิด keyframe alignment แล้วอาการหายหรือยังคงอยู่ เสียงที่เล่นต่อได้ช่วยบอกว่าควรตรวจเส้นทางวิดีโอเพิ่มเติม แต่ไม่ได้ตัดปัญหาเครือข่ายหรือ segment ออกทั้งหมด

การที่ Android เล่นได้ไม่ยืนยันว่า stream ถูกต้องทุกด้าน และไม่ได้หมายความว่า iPhone เสีย เส้นทางถอดรหัสของแต่ละระบบอาจต่างกัน รวมถึง hardware decoder; Apple มี [VideoToolbox](https://developer.apple.com/documentation/videotoolbox) สำหรับเข้าถึงการเข้ารหัสและถอดรหัสด้วยฮาร์ดแวร์ ข้อมูลนี้เป็นเหตุผลให้ทดสอบความเข้ากันได้ ไม่ใช่หลักฐานว่า VideoToolbox เป็นสาเหตุของอาการนี้

การเปลี่ยนภาษาฝั่ง server จาก C เป็น Go ไม่ได้ทำให้ decoder ในโทรศัพท์เปลี่ยนตาม ถ้า Go ส่ง bitstream, ขอบ segment หรือ timestamp ที่มีปัญหาเหมือนเดิม อาการก็อาจยังอยู่ ส่วนการแก้ไขจาก fork ที่ตรวจไว้ใน [fork-fixes.md](fork-fixes.md) ยังไม่มีรายการที่พิสูจน์ว่าแก้อาการภาพเขียว/ภาพแตกบน iOS ในไฟล์นี้โดยตรง

### เก็บชุดทดสอบที่ทำซ้ำได้ก่อน

ใช้ไฟล์ที่เกิดปัญหาหนึ่งไฟล์ ระบุรุ่น iPhone, เวอร์ชัน iOS, browser/player, ความละเอียดที่เลือก และเวลาที่เริ่มผิดปกติ เช่น “เล่นจากต้น 00:12 แล้วภาพแตก แต่เสียงต่อเนื่อง” แยกจากกรณีกระโดดเวลา เปลี่ยนความละเอียด หรือเปลี่ยนคลิปแล้วจึงเกิดอาการ

ทดสอบบน **iPhone เครื่องเดิม** เครือข่ายเดิม และช่วงเวลาในวิดีโอเดียวกัน:

| การทดสอบ | สิ่งที่ช่วยแยกได้ |
| --- | --- |
| เปิด MP4 ต้นฉบับโดยตรง แล้วเปิด HLS ที่สร้างจาก MP4 เดียวกัน | ถ้า MP4 ปกติแต่ HLS ผิด ให้เน้นการแพ็กเกจ ขอบ segment, timestamp และการส่งผ่าน proxy; ยังไม่ใช่ข้อสรุปว่า codec ไม่มีปัญหา |
| เปิด HLS จาก backend ทดสอบ แล้วเปิดผ่าน public proxy/CDN | ถ้าเสียเฉพาะ public URL ให้ตรวจ MIME, cache, rewrite และ response body |
| ใช้หน้าเล่นวิดีโอแบบเรียบง่ายเทียบกับ player เดิม | ช่วยแยกปัญหาการตั้งค่า player หรือการเปลี่ยน rendition; ต้องบันทึกว่าใช้ native HLS หรือ player path ใดจริง |
| เลือก rendition เดิมคงที่ แล้วทดสอบการเปลี่ยน rendition แยกต่างหาก | ช่วยตรวจว่าปัญหาเกี่ยวกับการสลับ codec/ความละเอียดหรือไม่ |

MP4 สำหรับการเปรียบเทียบแรกควรเป็นไฟล์ต้นฉบับที่ให้บริการด้วย HTTP โดยตรง หากใช้ `/mp4/` ของ go-vod จะผ่านการสร้าง container ใหม่ จึงไม่ใช่การทดสอบ “ต้นฉบับที่ไม่ผ่าน packager” อย่างแท้จริง ถ้า MP4 ต้นฉบับก็มีอาการบนเครื่องเดิม ให้เก็บ codec/profile/level/pixel format และตรวจ bitstream ก่อนแก้ HLS

### สมมติฐาน A: segment ไม่เริ่มที่เฟรมที่ถอดรหัสได้อย่างอิสระ

ค่าปัจจุบันที่ตรวจจาก repository:

- Go ใช้ `align_keyframes: false` โดยค่าเริ่มต้น และใน `configs/vdohide.json` ก็ตั้งเป็น `false`
- C เดิมมีค่าเริ่มต้น `vod_align_segments_to_key_frames off`
- `server-storage/nginx/vod/install.sh` ตั้ง target segment เป็น 4000 ms, ใช้ `accurate` แต่ไม่ได้เปิด keyframe alignment; ยังไม่ยืนยันว่าเครื่อง production ใช้ config นี้จริง
- ใน C การจัดขอบ MP4 ตาม STSS ถูกเปิดเมื่อ flag alignment เป็นจริง ไม่มีการขยับไป keyframe ให้อัตโนมัติสำหรับ HLS ปกติเมื่อปิด flag นี้

`accurate` หมายถึงคำนวณระยะเวลาจาก frame จริง ไม่ได้แปลว่า segment จะเริ่มด้วย IDR เสมอ ถ้า keyframe ของต้นฉบับตรงทุกขอบ 4 วินาทีอยู่แล้ว การปิด alignment อาจไม่แสดงปัญหา จึงต้องดู sample ที่ส่งจริง

Apple กำหนดให้ video segment เริ่มด้วย IDR; สำหรับ TS ต้องมี continuity counter และ timestamp ต่อเนื่อง และผลรวม `EXTINF` ต้องใกล้กับระยะเวลาจริงตามเกณฑ์ของเอกสาร ดูข้อ 7.1–7.4 และ 8.1 ใน [HLS Authoring Specification](https://developer.apple.com/streaming/hls-authoring-specification-for-apple-devices.html)

หากจะทดสอบ alignment ให้ทำใน instance/location สำหรับทดสอบ โดยคงค่าอื่นเดิมและเปลี่ยนเพียงรายการเดียว:

```json
{
  "align_keyframes": true
}
```

JSON ข้างต้นเป็นค่าที่นำไปแก้ใน config ทดสอบ ไม่ใช่ config พร้อมใช้งานทั้งชุด สำหรับ C ใช้ directive ใน location ทดสอบ:

```nginx
vod_align_segments_to_key_frames on;
```

หลังเปลี่ยน ขอบและระยะเวลา segment อาจเปลี่ยน รวมถึงเลข segment ที่อาจข้าม เช่น 1, 3, 5 ควรใช้ URL/asset ID ชุดใหม่ให้ทั้ง playlist, init และ media segment เพื่อไม่ปนของเก่าที่ cache ไว้ การเติม query เฉพาะ master playlist ไม่รับประกันว่า URL ลูกจะหลุด cache ด้วย

Alignment ไม่ได้สร้าง IDR ใหม่ หากต้นฉบับใช้ open GOP หรือมีการอ้างอิงข้ามขอบ ต้องตรวจ NAL/decoder เพิ่มเติม เครื่องหมาย keyframe `K` จาก ffprobe เป็นจุดเริ่มตรวจ ไม่ใช่หลักฐานเพียงพอว่าเป็น IDR ตามข้อกำหนด

### สมมติฐาน B: public proxy ส่ง TS เป็น `image/jpeg`

installer C เดิมมี route ที่เปลี่ยนชื่อ segment จาก `.ts` เป็น `.jpeg` แล้วลบ Content-Type จาก backend และเติม `image/jpeg` ทั้งที่ body ยังเป็น MPEG-TS การเปลี่ยนนามสกุลไม่เปลี่ยนรูปแบบข้อมูล และ MIME นี้ไม่ตรงกับเนื้อหา Apple ระบุ MIME ที่แนะนำสำหรับ MPEG-TS เป็น `video/mp2t` ในข้อ 10.4 ของ [HLS Authoring Specification](https://developer.apple.com/streaming/hls-authoring-specification-for-apple-devices.html)

นี่เป็นข้อผิดรูปแบบที่ตรวจพบใน installer แต่ยังไม่พิสูจน์ว่าเป็นต้นเหตุของภาพแตก ต้องอ่าน response จริงและเปรียบเทียบเส้นทางที่ส่ง **bytes เดียวกัน** ด้วย MIME ถูกต้อง โดยยังไม่เปลี่ยน codec หรือ GOP พร้อมกัน

```powershell
curl.exe -sS -D segment.headers -o segment.ts "https://media.example/REPLACE_WITH_ACTUAL_SEGMENT_URL"
```

ตรวจ status, `Content-Type`, `Content-Length`, `Content-Range`, `Content-Encoding`, `ETag`, `Age` และ header cache ของ CDN ตามที่ระบบมี อย่าอาศัย `HEAD` เพียงอย่างเดียว เพราะเส้นทาง `GET` อาจผ่านกฎต่างกัน ถ้า URL ส่งหน้า error/HTML กลับมาด้วย status 200 ต้องแก้ routing/origin ก่อนวิเคราะห์ decoder

### สมมติฐาน C: รอยต่อคลิปหรือ presentation timeline

ทั้ง preset Go และ installer C ที่ตรวจมีการเปิด `continuous_timestamps`/`vod_force_continuous_timestamps` และ `ignore_edit_list`/`vod_ignore_edit_list` การบังคับ continuous ใน C ทำให้ไม่ใช้ discontinuity จาก mapping ส่วนการข้าม edit list ทำให้ไม่ใช้ presentation offset ที่ MP4 ระบุไว้

ให้ตรวจสองส่วนนี้เป็นพิเศษเมื่อมีหลายคลิปต่อกัน มี codec configuration เปลี่ยน หรืออาการเกิดตรงจุดต่อ แต่ไม่ควรสลับค่าทั้งหมดพร้อมกัน และไม่ควรสรุปว่าเป็นสาเหตุจากการมี flag อย่างเดียว สำหรับไฟล์คลิปเดียวบางไฟล์ ผลอาจต่างจากงาน concat มาก

### ตรวจต้นฉบับและ segment ที่ติดกัน

อ่านคุณสมบัติพื้นฐานของไฟล์ก่อน:

```powershell
ffprobe -v error -show_entries "format=duration,size:stream=index,codec_name,codec_tag_string,profile,level,pix_fmt,width,height,r_frame_rate,avg_frame_rate,time_base,start_time,duration,nb_frames,sample_rate,channels" -of json "source.mp4"
```

เก็บ media playlist ที่มีอาการ แล้วดาวน์โหลด segment ก่อนเกิดอาการและ segment ถัดไป **ตามลำดับ URL ใน playlist** ไม่เดาจากเลขไฟล์ `N+1` เพราะเลขอาจข้ามได้ หากมีการเข้ารหัส ต้องมีขั้นตอนถอดรหัสที่ได้รับอนุญาตก่อนใช้คำสั่งตรวจ payload; ถ้าเป็น fMP4 ต้องใช้ initialization segment ที่ตรงกับ media segment ด้วย

สำหรับ TS ที่ไม่เข้ารหัส ตรวจทั้ง video และ audio ของแต่ละไฟล์:

```powershell
ffprobe -v warning -select_streams v:0 -show_packets -show_entries "packet=pts_time,dts_time,duration_time,flags,pos,size" -of csv "segment-before.ts"
ffprobe -v warning -select_streams v:0 -show_packets -show_entries "packet=pts_time,dts_time,duration_time,flags,pos,size" -of csv "segment-after.ts"
ffprobe -v warning -select_streams a:0 -show_packets -show_entries "packet=pts_time,dts_time,duration_time,flags,pos,size" -of csv "segment-after.ts"
ffmpeg -v warning -i "segment-after.ts" -map 0:v:0 -f null -
```

ดู first/last DTS, PTS, duration, keyframe, จำนวน packet และข้อความ missing reference/invalid NAL/decode error เทียบกับ `EXTINF` และจุด discontinuity ใน playlist วิดีโอที่มี B-frame อาจมี PTS ไม่เรียงตามลำดับ decode; อย่าตีความว่าการเรียง PTS ต่างจาก DTS เป็นข้อผิดพลาดโดยอัตโนมัติ

แม้ decode ด้วย FFmpeg บน PC สำเร็จ ก็ยังไม่ได้รับรองว่า iPhone จะเล่นได้ถูกต้อง ต้องกลับไปทดสอบช่วงเดิมบนเครื่องที่มีอาการเสมอ การตัดสินว่าเป็น IDR จริง, open GOP, SPS/PPS/VPS ไม่ครบ หรือ NAL length ผิด ต้องตรวจ bitstream เพิ่ม ไม่สามารถฟันธงจากภาพหน้าจอหรือคำว่า “scrambled” อย่างเดียว

ยังไม่ควร re-encode ไฟล์ทั้งหมดเพื่อทดลอง หากต้องทดสอบ encoding ใหม่ ให้ใช้สำเนาช่วงสั้นที่ทำให้เกิดอาการได้ก่อน บันทึกว่า remux หรือ re-encode และเปลี่ยนอะไรบ้าง เพื่อแยกสาเหตุได้

## 2. วิดีโอยาว: เปิดไม่ได้ ใช้ RAM สูง หรือเริ่มตอบช้า

โค้ดปัจจุบันไม่ได้รับประกันว่าทุกไฟล์ความยาว 10 ชั่วโมงจะเปิดได้ ข้อจำกัดนับตามจำนวน sample ของทุก track ใน source และรูปแบบ metadata ไม่ใช่แค่จำนวนชั่วโมงหรือขนาดไฟล์

| ข้อจำกัดใน Go ปัจจุบัน | ความหมาย |
| --- | --- |
| `max_frames` ค่าเริ่มต้น 1,048,576 | นับ sample รวมต่อ source ทั้ง video/audio/track อื่นก่อนเลือก track ไม่ใช่เฉพาะ video frame |
| preset VdoHide ตั้ง `max_frames: 5000000` | เพิ่มเพดานรายการข้างต้น แต่ไม่ได้ยกเลิกเพดานดัชนีด้านล่าง |
| `max_index_bytes` ใน JSON ค่าเริ่มต้น 512 MiB | เงื่อนไขใช้ 192 bytes ต่อ sample จึงจำกัดไว้ประมาณ 2,796,202 samples ปรับแยกต่อ location ได้ |
| `max_metadata_bytes` | จำกัดข้อมูล metadata ที่อ่าน ไม่ใช่ค่าเดียวกับ `max_index_bytes` เพิ่มรายการนี้อย่างเดียวไม่ปลดล็อกเพดาน sample index |
| `segment_max_frames` ค่าเริ่มต้น 65,536 | จำกัดต่อ track ในหนึ่ง segment เป็นอีกเงื่อนไขหนึ่ง แยกจากจำนวน sample ทั้งไฟล์ |

ตัวอย่างคำนวณสำหรับ 10 ชั่วโมง มีวิดีโอหนึ่ง track และ AAC หนึ่ง track ที่ 48 kHz/1024 samples ต่อ AAC frame โดยยังไม่รวม priming, track เพิ่มเติม หรือความคลาดเคลื่อนจากการปัดเศษ:

| ต้นฉบับสมมติ | Video samples | AAC frames | รวม |
| --- | ---: | ---: | ---: |
| 30 fps | 1,080,000 | 1,687,500 | 2,767,500 |
| 60 fps | 2,160,000 | 1,687,500 | 3,847,500 |

ทั้งสองกรณีเกิน `max_frames` ค่าเริ่มต้น ส่วน preset 5 ล้านยังติดเพดานดัชนี: กรณี 30 fps อยู่ใกล้ขอบมากและอาจเจอข้อจำกัดอื่น; กรณี 60 fps เกินเพดาน 512 MiB/192 อยู่แล้ว ตัวเลขนี้เป็นการคำนวณจากเงื่อนไขในโค้ด **ไม่ใช่ผลทดสอบเล่นวิดีโอจริง 10 ชั่วโมง** จำนวนช่องเสียงไม่ใช่ตัวคูณจำนวน AAC frame ตรง ๆ แต่การมีหลาย audio track เพิ่มจำนวน sample รวม

การขอเฉพาะ `-v1` หรือ clip ช่วงสั้นจาก source เดิมไม่รับประกันว่าจะหลบเพดานได้ เพราะ parser สร้าง sample index ก่อน selection/clipping การแยกเป็น source ใหม่เป็นการเปลี่ยน input จริง และต้องตรวจ timestamp/keyframe ของไฟล์ใหม่ด้วย

### RAM และ cache ไม่ใช่เพดานเดียวกัน

ค่า `cache_bytes` เริ่มต้น 128 MiB แบ่งให้ metadata cache 64 MiB หากไม่ได้กำหนด `metadata_cache_bytes` เอง การคิดน้ำหนัก cache ปัจจุบันประมาณ 128 bytes ต่อ sample บวกข้อมูลประกอบ แต่ parser มี budget ดัชนี 192 bytes ต่อ sample และมีการ clone sample slices ระหว่าง cache/แต่ละ request

ดังนั้น metadata cache 64 MiB ไม่ได้แปลว่า process ใช้ RAM รวมไม่เกิน 64 MiB และไฟล์ที่ metadata ใหญ่เกิน cache อาจเปิดได้แต่ไม่ถูกเก็บไว้ ทำให้ request ถัดไปต้อง parse ใหม่ ดู cache miss/store error, RAM ของ process, จำนวน request พร้อมกัน และ latency ก่อนเพิ่มขนาด cache

ในตัวอย่าง standalone กำหนด `"vod_metadata_cache": 268435456` ที่ `/mapped/` เท่านั้น ให้มีที่เก็บดัชนีรวม 256 MiB แคชใช้หน่วยความจำตามข้อมูลจริงและลบรายการที่ไม่ได้ใช้นานที่สุดเมื่อเต็ม ดัชนีที่ตรวจสอบเวอร์ชันได้จะต่ออายุเมื่อถูกใช้ ตั้งด้วย `metadata_cache_ttl_seconds` หน่วยวินาที ค่าเริ่มต้น 21600 (6 ชั่วโมง) ตั้ง 31536000 สำหรับ 365 วัน หรือ 0 เพื่อให้ลบตามความจุอย่างเดียว ดู [การตั้งค่าแคชและการอ่านล่วงหน้า](manual.th.md) เมื่อขนาดไฟล์หรือค่าที่ใช้ตรวจสอบเวอร์ชันเปลี่ยน ระบบจะสร้างดัชนีใหม่

ถ้าโหลดช้าทุกช่วง ให้เปิด `/vod_status?format=prom` ดู `vod_cache_store_err{cache="metadata_cache"}` และ `vod_cache_fetch_hit{cache="metadata_cache"}` ก่อนและหลังขอ playlist กับ segment ถัดไป หากเก็บแคชไม่สำเร็จทุกครั้ง ให้ตรวจงบของ location นั้น ต้นทาง HTTP ต้องส่ง `206 Partial Content` และควรมี ETag แบบ strong หรือ Last-Modified ที่ถูกต้อง เมื่อไม่มีตัวระบุเวอร์ชันที่ใช้ได้ Go จะไม่ใช้ดัชนีเดิมข้ามคำขอ

Progressive MP4 รองรับการอ่าน payload แบบ lazy และ HTTP Range โดยไม่โหลดเนื้อไฟล์ทั้งหมด แต่ยังต้องสร้าง header/sample tables ก่อน รุ่นนี้สร้าง `stts`/`ctts` ด้วยการเพิ่มข้อมูลท้ายบัฟเฟอร์เพื่อลดการคัดลอกเมื่อเวลาเฟรมเปลี่ยนถี่ และ `moov` ถูกสร้างสองรอบ ไม่ควรใช้ผลทดสอบ range ของไฟล์จำลองขนาดใหญ่แทนการวัด latency/RAM ของ MP4 ยาวที่มี B-frame/VFR จริง

เมื่อเจอ `sample limit exceeded` ให้เก็บจำนวน sample ทุก track, config ที่โหลดจริง และชื่อ endpoint การเพิ่ม `max_frames` อย่างเดียวไม่แก้ทุกเพดาน และไม่ได้แก้ต้นทุนการ clone/สร้าง header

## 3. Remote source อ่านไม่ได้ แม้เปิด URL ใน browser ได้

Go อ่านต้นฉบับด้วย HTTP byte ranges การเปิด URL แบบ GET ทั้งไฟล์ได้ยังไม่พอ origin ต้องตอบ `206 Partial Content` และ `Content-Range` ถูกต้อง พร้อมข้อมูลไม่เปลี่ยนระหว่างอ่าน

```powershell
curl.exe -sS -D range.headers -H "Range: bytes=0-0" -H "Accept-Encoding: identity" -o range.bin "https://origin.example/REPLACE_WITH_SOURCE.mp4"
```

ควรได้ `206` กับ `Content-Range: bytes 0-0/TOTAL_SIZE` และ body หนึ่ง byte หากได้ `200` ทั้งไฟล์, redirect ไปหน้า login, `Content-Encoding` แบบบีบอัด หรือ range/ขนาดเปลี่ยน ให้แก้เส้นทาง origin/CDN/auth ก่อน Go ตรวจ ETag/Last-Modified ระหว่างอ่านด้วย การแทนที่ไฟล์ที่ URL เดิมขณะมี request อาจทำให้การอ่านถูกปฏิเสธเพื่อไม่ผสม bytes คนละเวอร์ชัน

เก็บ HTTP status และ header ที่เกี่ยวข้องโดยปิดบัง token/cookie ก่อนแชร์ ไม่ใส่ secret ลงในรายงานหรือ URL ตัวอย่าง

## 4. เข้าใจ input format กับ output format ให้ตรงกัน

Input หลักคือ MP4/ISO BMFF/QuickTime และคำบรรยาย WebVTT, SRT, TTML/DFXP, CAP ตาม [compatibility.md](compatibility.md) การรองรับ **WebM output ของ DASH** ไม่ได้หมายความว่า service รับไฟล์ MKV/WebM เป็น input ใน baseline นี้

การรู้จัก codec ใน MP4 ก็ไม่ได้หมายความว่าทุก protocol ส่ง codec นั้นได้ เช่น HDS/MSS มีข้อจำกัด codec ของตนเอง หาก log แจ้ง unsupported codec ให้ตรวจทั้ง codec และ protocol ปลายทาง ไม่แก้ด้วยการเปลี่ยนนามสกุลไฟล์

MP4 track เดียวที่ใช้ codec descriptions ต่างกันหลายรายการใน `stsd` ถูกปฏิเสธใน Go ปัจจุบัน รองรับ description เดียวหรือคู่ encrypted/clear ที่ตรงกัน ส่วนการเปลี่ยน codec configuration ระหว่าง mapped clips ใช้เส้นทาง per-clip initialization แยกต่างหาก

## 5. Cache และ HTTP error ที่พบบ่อย

เมื่อเปลี่ยน segment duration, alignment, container, source bytes หรือ mapping ให้ตรวจ cache ทุกชั้น: player/browser, CDN/public proxy, response cache, mapping cache และ metadata cache การ reload config/backend ไม่ได้ล้าง CDN อัตโนมัติ installer เดิมตั้ง media segment เป็น immutable อายุยาว จึงควรทดสอบด้วย URL ชุดใหม่แทนการผสม playlist ใหม่กับ segment เก่า

`/vod_status` ใช้ดู counter/cache ของ Go ได้ แต่ `?reset=1` เป็นการ reset สถิติ ไม่ใช่คำสั่งลบ cached media ทั้งระบบ และตัวเลขของ Go ไม่ได้รวม cache ใน public proxy/CDN

| อาการ/HTTP status | ตรวจอะไรต่อ |
| --- | --- |
| 400 | รูปแบบ URL, selector, จำนวน segment/clip และพารามิเตอร์; ใช้ชื่อไฟล์ที่ playlist สร้างจริง |
| 403 | สิทธิ์อ่านไฟล์และ path confinement ของ local source; ตรวจด้วย account ที่รัน service |
| 404 | อาจเป็นไฟล์ไม่พบ **หรือ media data ไม่ผ่าน parser** เพราะ Go คงการตอบ bad-data แบบ C; อ่าน error log ก่อนสรุปว่า path ผิด |
| 502 | origin ตอบ error หรือ status ที่ใช้ไม่ได้ รวมถึงตอบ 200 แทน 206 สำหรับ Range |
| 503 | mapping response ไม่ถูกต้อง; ตรวจ JSON/schema และ status ของ mapping service |
| 504 | request/upstream/transform เกินเวลา; ดูว่าเวลาหมดระหว่างอ่าน source, parse หรือ FFmpeg |
| 500 | อ่าน error log ระบุสาเหตุ; เช่น range header ผิดรูปแบบหรือข้อผิดพลาดที่ไม่มี status mapping เฉพาะ ไม่ควรเดาจาก status อย่างเดียว |
| ได้ 200 แต่เล่นไม่ได้ | ตรวจว่า body เป็น playlist/media จริง, MIME, init/key/segment URL และ response จากแต่ละชั้น |

สำหรับ thumbnail/sprite/audio transform ต้องมี FFmpeg ที่ service เรียกได้ ตรวจ path, encoder ที่ติดตั้ง, worker limit และ timeout ก่อนปรับ media packager การที่ HLS remux ทำงานไม่ได้ยืนยันว่า FFmpeg transform พร้อมใช้งาน

## 6. ข้อมูลที่ควรส่งเมื่อต้องตรวจต่อ

ส่งเวอร์ชัน Go/C ที่ใช้, config ที่โหลดจริงโดยปิดบัง secret, endpoint และเวลาที่เกิดอาการ, master/media playlist, header ของ request ที่ผิด, และ segment ก่อน/หลังจุดเกิดอาการที่ได้รับอนุญาตให้ตรวจ พร้อมผล ffprobe ของต้นฉบับ ระบุด้วยว่าทดสอบ MP4 และ HLS บน iPhone เครื่องเดียวกันแล้วได้ผลอย่างไร

ถ้ามี Mac สามารถใช้เครื่องมือตรวจ HLS ตามหัวข้อ Testing your streams ใน [เอกสาร Apple](https://developer.apple.com/streaming/hls-authoring-specification-for-apple-devices.html) เป็นหลักฐานเพิ่ม แต่ผล validator หรือ FFmpeg ผ่านอย่างเดียวไม่แทนผลเล่นบนอุปกรณ์ที่มีอาการจริง การทดสอบอ้างอิง C ที่ทำซ้ำได้ของโครงการอยู่ใน [reproduce.md](reproduce.md)
