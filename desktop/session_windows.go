package main

import (
	"bytes"
	"unsafe"

	"golang.org/x/sys/windows"
)

// DPAPI's default scope is the signed-in Windows user. The origin is required
// again at decryption, even if the file is moved to another server's path.
func deviceSessionData(data []byte, origin string, protect bool) ([]byte, error) {
	entropy := []byte("FineSub Review session\x00" + origin)
	context := windows.DataBlob{Size: uint32(len(entropy)), Data: &entropy[0]}
	input := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var output windows.DataBlob
	var err error
	if protect {
		err = windows.CryptProtectData(&input, nil, &context, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output)
	} else {
		err = windows.CryptUnprotectData(&input, nil, &context, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(output.Data)))
	buffer := unsafe.Slice(output.Data, output.Size)
	defer clear(buffer)
	return bytes.Clone(buffer), nil
}
