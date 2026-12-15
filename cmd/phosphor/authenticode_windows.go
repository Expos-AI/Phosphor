//go:build windows

package main

import (
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	crypt32           = windows.NewLazySystemDLL("crypt32.dll")
	pCryptMsgGetParam = crypt32.NewProc("CryptMsgGetParam")
	pCryptMsgClose    = crypt32.NewProc("CryptMsgClose")
)

const cmsgSignerCertInfoParam = 7 // CMSG_SIGNER_CERT_INFO_PARAM

// verifySigned checks that the file at path carries a valid Authenticode
// signature that Windows trusts, and that the certificate that made it names
// signer (compared case-insensitively, as a substring of the subject's
// display name). It is for programs Phosphor runs with administrator rights
// after downloading them: HTTPS proves where a file came from, the signature
// proves who built it.
func verifySigned(path, signer string) (string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	file := windows.WinTrustFileInfo{FilePath: p}
	file.Size = uint32(unsafe.Sizeof(file))
	data := windows.WinTrustData{
		UIChoice:                        windows.WTD_UI_NONE,
		RevocationChecks:                windows.WTD_REVOKE_NONE, // works offline; the chain and signature are still checked
		UnionChoice:                     windows.WTD_CHOICE_FILE,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&file),
		StateAction:                     windows.WTD_STATEACTION_VERIFY,
		ProvFlags:                       windows.WTD_SAFER_FLAG,
	}
	data.Size = uint32(unsafe.Sizeof(data))
	verr := windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	data.StateAction = windows.WTD_STATEACTION_CLOSE
	_ = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	if verr != nil {
		return "", fmt.Errorf("its signature isn't valid (%w)", verr)
	}
	name, err := signerName(p)
	if err != nil {
		return "", fmt.Errorf("can't read who signed it: %w", err)
	}
	if !strings.Contains(strings.ToLower(name), strings.ToLower(signer)) {
		return name, fmt.Errorf("it is signed by %q, not by %s", name, signer)
	}
	return name, nil
}

// signerName is the display name of the certificate that made the file's
// signature: the one the signature names by issuer and serial number, not
// just any certificate carried in the file (a file can carry extra ones).
func signerName(path *uint16) (string, error) {
	var enc, ctype, ftype uint32
	var store, msg windows.Handle
	if err := windows.CryptQueryObject(windows.CERT_QUERY_OBJECT_FILE, unsafe.Pointer(path),
		windows.CERT_QUERY_CONTENT_FLAG_PKCS7_SIGNED_EMBED, windows.CERT_QUERY_FORMAT_FLAG_BINARY, 0,
		&enc, &ctype, &ftype, &store, &msg, nil); err != nil {
		return "", err
	}
	defer windows.CertCloseStore(store, 0)
	defer pCryptMsgClose.Call(uintptr(msg))
	var size uint32
	if r, _, err := pCryptMsgGetParam.Call(uintptr(msg), cmsgSignerCertInfoParam, 0, 0, uintptr(unsafe.Pointer(&size))); r == 0 {
		return "", fmt.Errorf("CryptMsgGetParam: %w", err)
	}
	if size < uint32(unsafe.Sizeof(windows.CertInfo{})) || size > 1<<20 {
		return "", errors.New("unexpected signer information")
	}
	buf := make([]byte, size)
	if r, _, err := pCryptMsgGetParam.Call(uintptr(msg), cmsgSignerCertInfoParam, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r == 0 {
		return "", fmt.Errorf("CryptMsgGetParam: %w", err)
	}
	cert, err := windows.CertFindCertificateInStore(store, windows.X509_ASN_ENCODING|windows.PKCS_7_ASN_ENCODING, 0,
		windows.CERT_FIND_SUBJECT_CERT, unsafe.Pointer(&buf[0]), nil)
	if err != nil {
		return "", err
	}
	defer windows.CertFreeCertificateContext(cert)
	n := windows.CertGetNameString(cert, windows.CERT_NAME_SIMPLE_DISPLAY_TYPE, 0, nil, nil, 0)
	if n <= 1 {
		return "", errors.New("the signing certificate has no name")
	}
	name := make([]uint16, n)
	windows.CertGetNameString(cert, windows.CERT_NAME_SIMPLE_DISPLAY_TYPE, 0, nil, &name[0], n)
	return windows.UTF16ToString(name), nil
}
