//go:build darwin && cgo

package store

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#cgo CFLAGS: -Wno-deprecated-declarations
#include <Security/Security.h>
static int lockStatus(void) {
 SecKeychainRef keychain = NULL;
 SecKeychainStatus status = 0;
 OSStatus result = SecKeychainCopyDefault(&keychain);
 if (!keychain) return -1;
 if (result == errSecSuccess) result = SecKeychainGetStatus(keychain, &status);
 CFRelease(keychain);
 if (result != errSecSuccess) return -1;
 return !(status & kSecUnlockStateStatus);
}
*/
import "C"

// DefaultKeychainLocked queries only lock state, never key material.
func DefaultKeychainLocked() *bool {
	v := C.lockStatus()
	if v < 0 {
		return nil
	}
	locked := v == 1
	return &locked
}
