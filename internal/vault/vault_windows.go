//go:build windows

package vault

import (
	"encoding/base64"
	"errors"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func sealPlatform(_ string, plaintext string) (string, error) {
	in := []byte(plaintext)
	if len(in) == 0 {
		return "", nil
	}
	var inBlob windows.DataBlob
	inBlob.Size = uint32(len(in))
	inBlob.Data = &in[0]

	var outBlob windows.DataBlob
	// CRYPTPROTECT_UI_FORBIDDEN = 0x1，绑定当前 Windows 用户账户（DPAPI）
	if err := windows.CryptProtectData(&inBlob, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &outBlob); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data)))

	out := unsafe.Slice(outBlob.Data, outBlob.Size)
	copied := make([]byte, len(out))
	copy(copied, out)
	return prefixDPAPI + base64.StdEncoding.EncodeToString(copied), nil
}

func unsealPlatform(_ string, value string) (string, error) {
	if !strings.HasPrefix(value, prefixDPAPI) {
		return "", errors.New("unsupported vault prefix on windows")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, prefixDPAPI))
	if err != nil || len(raw) == 0 {
		return "", errors.New("invalid dpapi ciphertext")
	}
	var inBlob windows.DataBlob
	inBlob.Size = uint32(len(raw))
	inBlob.Data = &raw[0]

	var outBlob windows.DataBlob
	if err := windows.CryptUnprotectData(&inBlob, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &outBlob); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data)))

	out := unsafe.Slice(outBlob.Data, outBlob.Size)
	return string(out), nil
}
