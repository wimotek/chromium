package crypto

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const CrockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var alphaMap = func() map[byte]int {
	m := make(map[byte]int, len(CrockfordAlphabet))
	for i := 0; i < len(CrockfordAlphabet); i++ {
		m[CrockfordAlphabet[i]] = i
	}
	return m
}()

var gs1Regex = regexp.MustCompile(`/01/(\d{8,14})/21/([A-Za-z0-9\-_]+)`)

func NormalizeCode(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	replacer := strings.NewReplacer("-", "", "_", "", " ", "", "O", "0", "I", "1", "L", "1")
	return replacer.Replace(s)
}

func FormatSerialCode(normalized string) string {
	clean := NormalizeCode(normalized)
	if len(clean) != 16 || !strings.HasPrefix(clean, "SN") {
		return strings.ToUpper(strings.TrimSpace(normalized))
	}
	return fmt.Sprintf("SN-%s-%s-%s-%s", clean[2:6], clean[6:10], clean[10:14], clean[14:16])
}

func ComputeCheckDigits(payload12, secretKey string) (string, error) {
	if len(payload12) != 12 {
		return "", errors.New("payload must be 12 characters")
	}
	weightedSum := 0
	for i := 0; i < len(payload12); i++ {
		val, ok := alphaMap[payload12[i]]
		if !ok {
			return "", fmt.Errorf("invalid Crockford character: %c", payload12[i])
		}
		weight := 1
		if i%2 == 1 {
			weight = 3
		}
		weight += i % 5
		weightedSum = (weightedSum + val*weight) % 32
	}
	structural := CrockfordAlphabet[(32-weightedSum)%32]

	mac := hmac.New(sha256.New, []byte(secretKey))
	mac.Write([]byte("SN:V1:" + payload12))
	sum := mac.Sum(nil)
	cryptoDigit := CrockfordAlphabet[sum[0]&31]

	return string([]byte{structural, cryptoDigit}), nil
}

func VerifyCodeChecksum(rawCode, secretKey string) (bool, string) {
	norm := NormalizeCode(rawCode)
	if len(norm) != 16 || !strings.HasPrefix(norm, "SN") {
		return false, strings.ToUpper(strings.TrimSpace(rawCode))
	}
	payload := norm[2:14]
	supplied := norm[14:16]
	expected, err := ComputeCheckDigits(payload, secretKey)
	if err != nil {
		return false, FormatSerialCode(norm)
	}
	return hmac.Equal([]byte(expected), []byte(supplied)), FormatSerialCode(norm)
}

func GenerateSingleCode(secretKey, batchSalt string) (code string, serial string, err error) {
	entropy := make([]byte, 16)
	if _, err := rand.Read(entropy); err != nil {
		return "", "", err
	}
	tsBuf := make([]byte, 8)
	binary.BigEndian.PutUint64(tsBuf, uint64(time.Now().UnixNano()))

	mac := hmac.New(sha256.New, []byte(secretKey))
	mac.Write(entropy)
	mac.Write([]byte(batchSalt))
	mac.Write(tsBuf)
	digest := mac.Sum(nil)

	var b strings.Builder
	b.Grow(12)
	for i := 0; i < 12; i++ {
		idx := (digest[i] ^ digest[i+12]) & 31
		b.WriteByte(CrockfordAlphabet[idx])
	}
	payload := b.String()
	ck, err := ComputeCheckDigits(payload, secretKey)
	if err != nil {
		return "", "", err
	}
	norm := "SN" + payload + ck
	return FormatSerialCode(norm), payload + ck, nil
}

func ExtractFromInput(input string) (code string, gtin string) {
	trimmed := strings.TrimSpace(input)
	if m := gs1Regex.FindStringSubmatch(trimmed); len(m) == 3 {
		serial := NormalizeCode(m[2])
		if !strings.HasPrefix(serial, "SN") {
			serial = "SN" + serial
		}
		return FormatSerialCode(serial), m[1]
	}
	return FormatSerialCode(trimmed), ""
}
