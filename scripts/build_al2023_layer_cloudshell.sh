#!/usr/bin/env bash
# Chạy trực tiếp script này trên AWS CloudShell (Miễn phí 100%, chạy sẵn Amazon Linux 2023 cùng OS với Lambda provided.al2023).
# Lưu ý: Trong AWS CloudShell, hãy chọn vùng (Region) trùng với Lambda; CloudShell mặc định là x86_64 hoặc bạn có thể kiểm tra `uname -m`.
# Script tải tesseract + thư viện phụ thuộc + model tessdata_fast nhẹ (~4 MB) và tạo trực tiếp Lambda Layer!

set -euo pipefail

WORK_DIR="$(mktemp -d)"
LAYER_DIR="${WORK_DIR}/layer"
RPM_DIR="${WORK_DIR}/rpms"
mkdir -p "${LAYER_DIR}/bin" "${LAYER_DIR}/lib" "${LAYER_DIR}/share/tessdata" "${RPM_DIR}"

ARCH="$(uname -m)"
echo "==> Đang tạo Tesseract Lambda Layer cho Amazon Linux 2023 (${ARCH})..."

# Tải gói tesseract & leptonica từ repo Amazon Linux 2023 / EPEL hoặc biên dịch gọn
sudo dnf install -y dnf-plugins-core cpio curl
if sudo dnf info tesseract >/dev/null 2>&1; then
  sudo dnf download --resolve --destdir="${RPM_DIR}" tesseract leptonica
  pushd "${WORK_DIR}/extract" >/dev/null 2>&1 || mkdir -p "${WORK_DIR}/extract" && cd "${WORK_DIR}/extract"
  for rpm in "${RPM_DIR}"/*.rpm; do
    rpm2cpio "${rpm}" | cpio -idmv 2>/dev/null
  done
  cp -a usr/bin/tesseract "${LAYER_DIR}/bin/"
  cp -a usr/lib64/*.so* "${LAYER_DIR}/lib/" 2>/dev/null || true
else
  echo "Repo mặc định chưa bật gói tesseract; bạn có thể dùng Dockerfile đính kèm để trích xuất /opt layer."
  exit 1
fi

echo "==> Tải model tessdata_fast gọn nhẹ (eng + vie)..."
curl -fsSL "https://github.com/tesseract-ocr/tessdata_fast/raw/main/eng.traineddata" \
  -o "${LAYER_DIR}/share/tessdata/eng.traineddata"
curl -fsSL "https://github.com/tesseract-ocr/tessdata_fast/raw/main/vie.traineddata" \
  -o "${LAYER_DIR}/share/tessdata/vie.traineddata"

cd "${LAYER_DIR}"
zip -r9 "${HOME}/tesseract-al2023-${ARCH}-layer.zip" bin lib share
echo "==> Hoàn tất: ${HOME}/tesseract-al2023-${ARCH}-layer.zip"
