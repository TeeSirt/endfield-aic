package gryphline

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"
)

const (
	AppCodeSKPort   = "6eb76d4e13aa36e6"
	AppCodeGiftCode = "d9f6dbb6bbd6bb33"
	AppCodeU8       = "973bd727dd11cbb6ead8"

	SKPortPlatform = "3"
	SKPortVersion  = "1.0.0"
)

type SignMode string

const (
	SignModeV2     SignMode = "v2"
	SignModeV1Cred SignMode = "v1-cred"
	SignModeV1Salt SignMode = "v1-salt"
)

// NormalizeAccountToken trims surrounding whitespace and decodes percent-encoded
// cookie values (e.g. %2F, %2B, %3D) without corrupting literal '+' characters.
func NormalizeAccountToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.Contains(trimmed, "%") {
		return trimmed
	}
	decoded, err := url.PathUnescape(trimmed)
	if err != nil {
		return trimmed
	}
	return decoded
}

type v2SignHeader struct {
	Platform  string `json:"platform"`
	Timestamp string `json:"timestamp"`
	DId       string `json:"dId"`
	VName     string `json:"vName"`
}

// SignV2 computes SKPort V2 request signature:
//
//	headerJson = {"platform":"3","timestamp":"<ts>","dId":"","vName":"1.0.0"}
//	hmacHex    = hex(HMAC-SHA256(path + bodyOrQuery + timestamp + headerJson, salt))
//	sign       = hex(MD5(hmacHex))
func SignV2(path, bodyOrQuery, timestamp, salt string) (sign string, headerJSON string) {
	b, _ := json.Marshal(v2SignHeader{
		Platform:  SKPortPlatform,
		Timestamp: timestamp,
		DId:       "",
		VName:     SKPortVersion,
	})
	headerJSON = string(b)

	mac := hmac.New(sha256.New, []byte(salt))
	mac.Write([]byte(path + bodyOrQuery + timestamp + headerJSON))
	hmacHex := hex.EncodeToString(mac.Sum(nil))

	sum := md5.Sum([]byte(hmacHex))
	return hex.EncodeToString(sum[:]), headerJSON
}

// SignV1Cred computes the V1 signature variant: MD5("timestamp=" + timestamp + "&cred=" + cred).
func SignV1Cred(timestamp, cred string) string {
	sum := md5.Sum([]byte("timestamp=" + timestamp + "&cred=" + cred))
	return hex.EncodeToString(sum[:])
}

// SignV1Salt computes the V1 signature variant: MD5(path + query + timestamp + salt).
func SignV1Salt(path, query, timestamp, salt string) string {
	sum := md5.Sum([]byte(path + query + timestamp + salt))
	return hex.EncodeToString(sum[:])
}

// Redact masks sensitive tokens for safe logging.
func Redact(s string) string {
	n := len(s)
	if n == 0 {
		return "<empty>"
	}
	if n <= 8 {
		return "[REDACTED]"
	}
	return s[:3] + "..." + s[n-3:]
}
