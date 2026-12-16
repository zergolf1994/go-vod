# ติดตั้ง Go-VOD บน Linux

ใช้เครื่องที่มี systemd, Bash, curl, Python 3, coreutils และ util-linux ตัวติดตั้งเลือกไบนารีจาก GitHub Releases ตามสถาปัตยกรรม x86_64 หรือ ARM64 งานที่เปิด transforms ต้องติดตั้ง FFmpeg แยก

## ติดตั้งจาก Release

ดาวน์โหลดสคริปต์จาก tag เดียวกับรุ่นที่ต้องการ แล้วตรวจไฟล์ก่อนรัน

```sh
curl -fsSL https://github.com/zergolf1994/go-vod/releases/download/v0.0.1/install.sh -o install.sh
less install.sh
sudo bash ./install.sh --version v0.0.1
curl -fsS http://127.0.0.1:8889/healthz
```

ถ้ามี archive อยู่แล้ว ให้ตรวจ SHA-256 เทียบกับ SHA256SUMS จาก Release แล้วแตกในโฟลเดอร์ใหม่และรันจากโฟลเดอร์นั้น

```sh
sudo bash ./install.sh --binary ./go-vod
```

## ตั้งค่าและเล่นวิดีโอ

บริการใช้ /opt/go-vod/config.json และเริ่มทำงานทุกครั้งที่เปิดเครื่อง วางสื่อใน /opt/go-vod/media และไฟล์ mapping ใน /opt/go-vod/mappings ให้บัญชี go-vod อ่านได้ เฉพาะผู้ดูแลควรมีสิทธิ์เขียน mapping เพราะโปรไฟล์นี้อนุญาต URL ภายในได้

```sh
sudo install -o root -g go-vod -m 0640 ./movie.mp4 /opt/go-vod/media/movie.mp4
curl -fsS http://127.0.0.1:8889/local/hls/movie.mp4/master.m3u8
sudo systemctl status go-vod --no-pager
sudo journalctl -u go-vod -n 50 --no-pager
```

เพิ่ม --port 8890 เพื่อเปลี่ยนพอร์ต หรือ --private เพื่อกลับมาใช้เฉพาะเครื่องนี้ เลือก --public เมื่อต้องการรับทุก IPv4 เท่านั้น ตัวเลือกนี้อาจเปิดพอร์ตใน UFW หรือ firewalld และปิด /vod_status กับ /remote/ แบบรับ URL อิสระของตัวอย่าง จำกัดผู้เข้าถึงก่อนเปิดให้บริการวิดีโอส่วนตัว

## อัปเดตและถอนการติดตั้ง

รันคำสั่งนี้ในโฟลเดอร์ที่เก็บ install.sh เพื่อใช้รุ่นล่าสุด การอัปเดตเริ่มบริการใหม่และเก็บ config เดิม หากต้องเปลี่ยนไฟล์ให้ระบุ --config พร้อมพาธไฟล์ใหม่

```sh
sudo bash ./install.sh
```

ถอนเฉพาะโปรแกรมและ service โดยเก็บ config.json, .env, media, mappings และบัญชีบริการไว้

```sh
sudo bash ./install.sh --uninstall
```
