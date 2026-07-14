package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"strconv"

	"github.com/kkdai/youtube/v2"
)

func main() {
	http.HandleFunc("/api/info", enableCORS(getVideoInfo))
	http.HandleFunc("/api/download", enableCORS(downloadVideo))

	// ปรับข้อความแจ้งเตือนให้สื่อความหมายชัดเจนขึ้น
	fmt.Println("Backend Download YouTube is running on port :48080 (You can access via your machine's IP)")

	// ใส่ "0.0.0.0:48080" เพื่อยอมรับการเชื่อมต่อจากภายนอกแบบ Explicit
	log.Fatal(http.ListenAndServe("0.0.0.0:48080", nil))
}

func enableCORS(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Set("Access-Control-Expose-Headers", "Content-Length, Content-Disposition")

		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}
		next(w, r)
	}
}

type FormatResp struct {
	Itag    int    `json:"itag"`
	Quality string `json:"quality"`
	Mime    string `json:"mime"`
	Height  int    `json:"height"`
	Type    string `json:"type"` // "video" หรือ "mp3"
}

func getVideoInfo(w http.ResponseWriter, r *http.Request) {
	videoURL := r.URL.Query().Get("url")
	if videoURL == "" {
		http.Error(w, "กรุณาระบุ URL", http.StatusBadRequest)
		return
	}

	client := youtube.Client{}
	video, err := client.GetVideo(videoURL)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// ใช้ Formats ทั้งหมดเพื่อดึงสตรีมที่เป็น Audio-only มาทำ MP3 ได้ด้วย
	formats := video.Formats
	videoID := video.ID
	thumbnailURL := fmt.Sprintf("https://img.youtube.com/vi/%s/maxresdefault.jpg", videoID)

	var response []FormatResp
	for _, f := range formats {
		if f.Height > 0 {
			// ส่วนของวิดีโอปกติ
			response = append(response, FormatResp{
				Itag:    f.ItagNo,
				Quality: fmt.Sprintf("%dp", f.Height),
				Mime:    f.MimeType,
				Height:  f.Height,
				Type:    "video",
			})
		} else if f.AudioChannels > 0 {
			// ส่วนของเสียงอย่างเดียว นำมาแปลงเป็นตัวเลือก MP3
			response = append(response, FormatResp{
				Itag:    f.ItagNo,
				Quality: "MP3 Audio (คุณภาพสูง)",
				Mime:    "audio/mpeg",
				Height:  0,
				Type:    "mp3",
			})
		}
	}

	// เรียงลำดับความละเอียดวิดีโอจากสูงไปต่ำ (ส่วน MP3 จะอยู่ท้ายสุดอัตโนมัติ)
	for i := 0; i < len(response); i++ {
		for j := i + 1; j < len(response); j++ {
			if response[i].Height < response[j].Height {
				response[i], response[j] = response[j], response[i]
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"title":     video.Title,
		"thumbnail": thumbnailURL,
		"formats":   response,
	})
}

func downloadVideo(w http.ResponseWriter, r *http.Request) {
	videoURL := r.URL.Query().Get("url")
	itagStr := r.URL.Query().Get("itag")
	downloadType := r.URL.Query().Get("type") // รับค่าประเภท เช่น "video" หรือ "mp3"

	itag, err := strconv.Atoi(itagStr)
	if err != nil {
		http.Error(w, "Itag ไม่ถูกต้อง", http.StatusBadRequest)
		return
	}

	client := youtube.Client{}
	video, err := client.GetVideo(videoURL)
	if err != nil {
		http.Error(w, "ไม่พบวิดีโอ", http.StatusNotFound)
		return
	}

	var format *youtube.Format
	for i := range video.Formats {
		if video.Formats[i].ItagNo == itag {
			format = &video.Formats[i]
			break
		}
	}

	if format == nil {
		http.Error(w, "ไม่พบความละเอียดที่เลือก", http.StatusBadRequest)
		return
	}

	stream, size, err := client.GetStream(video, format)
	if err != nil {
		log.Printf("Error getting stream: %v", err)
		http.Error(w, fmt.Sprintf("ไม่สามารถดาวน์โหลดได้: %v", err), http.StatusInternalServerError)
		return
	}
	defer stream.Close()

	// กรณีต้องการดาวน์โหลดเป็น MP3 (จะทำการ Transcode สดผ่าน FFmpeg)
	if downloadType == "mp3" {
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.mp3"`, video.Title))
		w.Header().Set("Content-Type", "audio/mpeg")
		// หมายเหตุ: การแปลงไฟล์แบบ Real-time จะไม่ทราบขนาด Content-Length ล่วงหน้า หน้าเว็บจะแสดง Progress แบบนับ MB แทน %

		// เรียกใช้ ffmpeg ดึงข้อมูลจาก pipe:0 (stdin) ปิดวิดีโอ (-vn) ปรับบิตเรตเสียงเป็น 192k และส่งออกทาง pipe:1 (stdout)
		cmd := exec.Command("ffmpeg", "-i", "pipe:0", "-vn", "-b:a", "192k", "-f", "mp3", "pipe:1")

		stdin, err := cmd.StdinPipe()
		if err != nil {
			http.Error(w, "Internal error setting up transcoder input", http.StatusInternalServerError)
			return
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			http.Error(w, "Internal error setting up transcoder output", http.StatusInternalServerError)
			return
		}

		if err := cmd.Start(); err != nil {
			log.Printf("FFmpeg start error: %v (ตรวจสอบว่าติดตั้ง FFmpeg บนเซิร์ฟเวอร์แล้วหรือยัง)", err)
			http.Error(w, "เซิร์ฟเวอร์ไม่ได้ติดตั้ง FFmpeg สำหรับแปลงไฟล์เสียง", http.StatusInternalServerError)
			return
		}

		// ส่งข้อมูลสตรีมจาก YouTube เข้าไปที่ stdin ของ FFmpeg
		go func() {
			defer stdin.Close()
			io.Copy(stdin, stream)
		}()

		// ดึงข้อมูลผลลัพธ์ MP3 จาก stdout ของ FFmpeg ส่งกลับไปหาผู้ใช้
		io.Copy(w, stdout)
		cmd.Wait()
		return
	}

	// กรณีดาวน์โหลดเป็นวิดีโอปกติ
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.mp4"`, video.Title))
	w.Header().Set("Content-Type", format.MimeType)
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))

	io.Copy(w, stream)
}
