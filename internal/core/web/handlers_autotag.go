package web

func UploadMaxBytes(maxFileSizeMB int) int64 { return int64(maxFileSizeMB) * 10 << 20 }
