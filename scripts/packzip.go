// Công cụ đóng gói file dist/function.zip ngay trên Windows nhưng vẫn giữ nguyên quyền thực thi
// Linux (chmod 0755) cho file binary "bootstrap" trên AWS Lambda provided.al2023.
// (Compress-Archive mặc định của Windows không gắn cờ Unix 0755 nên Lambda sẽ báo Permission denied).
package main

import (
	"archive/zip"
	"flag"
	"fmt"
	"io"
	"os"
	"time"
)

func main() {
	binPath := flag.String("bin", "dist/bootstrap", "Đường dẫn tới binary bootstrap đã biên dịch cho Linux")
	outZip := flag.String("out", "dist/function.zip", "Đường dẫn xuất file zip cho AWS Lambda")
	flag.Parse()

	inFile, err := os.Open(*binPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Lỗi mở binary %s: %v\n", *binPath, err)
		os.Exit(1)
	}
	defer inFile.Close()

	info, err := inFile.Stat()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Lỗi đọc thông tin file: %v\n", err)
		os.Exit(1)
	}

	outFile, err := os.Create(*outZip)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Lỗi tạo zip %s: %v\n", *outZip, err)
		os.Exit(1)
	}
	defer outFile.Close()

	zw := zip.NewWriter(outFile)
	hdr, err := zip.FileInfoHeader(info)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Lỗi tạo header zip: %v\n", err)
		os.Exit(1)
	}
	hdr.Name = "bootstrap"
	hdr.Method = zip.Deflate
	hdr.Modified = time.Now().UTC()
	hdr.SetMode(0o755) // Bắt buộc phải có +x cho AWS Lambda Custom Runtime

	w, err := zw.CreateHeader(hdr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Lỗi ghi header zip: %v\n", err)
		os.Exit(1)
	}
	if _, err := io.Copy(w, inFile); err != nil {
		fmt.Fprintf(os.Stderr, "Lỗi nén dữ liệu: %v\n", err)
		os.Exit(1)
	}
	if err := zw.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "Lỗi đóng file zip: %v\n", err)
		os.Exit(1)
	}

	zipInfo, _ := outFile.Stat()
	fmt.Printf("Đã đóng gói thành công %s (%.2f MB, mode 0755 cho bootstrap)\n",
		*outZip, float64(zipInfo.Size())/(1024*1024))
}
