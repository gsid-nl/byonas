//go:build linux && cgo

// Package pam checks a password against the system's PAM stack, the way login
// and sshd do, so that account locks, expiry and modules such as faillock
// apply to byonas too.
//
// It loads the runtime library (libpam.so.0) with dlopen and declares the few
// Linux-PAM functions it needs itself, so building needs a C compiler but not
// the PAM development headers. Linux-PAM's ABI has been stable for decades.
package pam

/*
#cgo LDFLAGS: -ldl
#include <dlfcn.h>
#include <stdlib.h>
#include <string.h>

typedef struct pam_handle pam_handle_t;
struct pam_message { int msg_style; const char *msg; };
struct pam_response { char *resp; int resp_retcode; };
struct pam_conv {
	int (*conv)(int, const struct pam_message **, struct pam_response **, void *);
	void *appdata_ptr;
};
static int (*pam_start)(const char *, const char *, const struct pam_conv *, pam_handle_t **);
static int (*pam_end)(pam_handle_t *, int);
static int (*pam_authenticate)(pam_handle_t *, int);
static int (*pam_acct_mgmt)(pam_handle_t *, int);
static int (*pam_set_item)(pam_handle_t *, int, const void *);
static const char *(*pam_strerror)(pam_handle_t *, int);

// byonas_load fills the pointers above; NULL on success, else what failed.
// Called once, from Go under a sync.Once.
static const char *byonas_load(void) {
	void *lib = dlopen("libpam.so.0", RTLD_NOW | RTLD_GLOBAL);
	if (!lib) return "cannot load libpam.so.0";
	pam_start = dlsym(lib, "pam_start");
	pam_end = dlsym(lib, "pam_end");
	pam_authenticate = dlsym(lib, "pam_authenticate");
	pam_acct_mgmt = dlsym(lib, "pam_acct_mgmt");
	pam_set_item = dlsym(lib, "pam_set_item");
	pam_strerror = dlsym(lib, "pam_strerror");
	if (!pam_start || !pam_end || !pam_authenticate || !pam_acct_mgmt || !pam_set_item || !pam_strerror)
		return "libpam.so.0 lacks a PAM function";
	return NULL;
}

static const char *byonas_strerror(int rc) { return pam_strerror(NULL, rc); }

enum {
	B_PAM_SUCCESS = 0,
	B_PAM_BUF_ERR = 5,
	B_PAM_CONV_ERR = 19,
	B_PAM_PROMPT_ECHO_OFF = 1,
	B_PAM_ERROR_MSG = 3,
	B_PAM_TEXT_INFO = 4,
	B_PAM_RHOST = 4,
	B_PAM_SILENT = 0x8000,
	B_PAM_DISALLOW_NULL_AUTHTOK = 0x0001,
};

static void wipe_free(char *s) {
	if (s) {
		explicit_bzero(s, strlen(s));
		free(s);
	}
}

// The conversation answers password prompts with the password and nothing
// else. A module that asks a question (a one-time code, a new password) fails
// the login: byonas cannot answer it.
static int byonas_conv(int n, const struct pam_message **msg, struct pam_response **resp, void *password) {
	if (n <= 0 || n > 32) return B_PAM_CONV_ERR;
	struct pam_response *r = calloc(n, sizeof(*r));
	if (!r) return B_PAM_BUF_ERR;
	for (int i = 0; i < n; i++) {
		switch (msg[i]->msg_style) {
		case B_PAM_PROMPT_ECHO_OFF:
			r[i].resp = strdup((const char *)password);
			if (!r[i].resp) goto fail;
			break;
		case B_PAM_ERROR_MSG:
		case B_PAM_TEXT_INFO:
			break;
		default:
			goto fail;
		}
	}
	*resp = r;
	return B_PAM_SUCCESS;
fail:
	for (int i = 0; i < n; i++) wipe_free(r[i].resp);
	free(r);
	return B_PAM_CONV_ERR;
}

static int byonas_check(const char *service, const char *user, char *password, const char *rhost) {
	struct pam_conv conv = { byonas_conv, password };
	pam_handle_t *h = NULL;
	int rc = pam_start(service, user, &conv, &h);
	if (rc != B_PAM_SUCCESS) return rc;
	if (rhost[0]) pam_set_item(h, B_PAM_RHOST, rhost);
	rc = pam_authenticate(h, B_PAM_SILENT | B_PAM_DISALLOW_NULL_AUTHTOK);
	if (rc == B_PAM_SUCCESS) rc = pam_acct_mgmt(h, B_PAM_SILENT | B_PAM_DISALLOW_NULL_AUTHTOK);
	pam_end(h, rc);
	return rc;
}

// byonas_account runs only the account stack: expiry and access rules, for a
// login that proved itself another way (a passkey).
static int byonas_account(const char *service, const char *user, const char *rhost) {
	struct pam_conv conv = { byonas_conv, (void *)"" };
	pam_handle_t *h = NULL;
	int rc = pam_start(service, user, &conv, &h);
	if (rc != B_PAM_SUCCESS) return rc;
	if (rhost[0]) pam_set_item(h, B_PAM_RHOST, rhost);
	rc = pam_acct_mgmt(h, B_PAM_SILENT);
	pam_end(h, rc);
	return rc;
}

static void byonas_wipe(char *s, size_t n) { explicit_bzero(s, n); }
*/
import "C"

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"
)

var (
	loadOnce sync.Once
	loadErr  error
)

// Linux-PAM return codes this package tells apart.
const (
	pamPermDenied      = 6
	pamAuthErr         = 7
	pamUserUnknown     = 10
	pamMaxTries        = 11
	pamNewAuthtokReqd  = 12
	pamAcctExpired     = 13
	pamAuthinfoUnavail = 9
)

func load() error {
	loadOnce.Do(func() {
		if msg := C.byonas_load(); msg != nil {
			loadErr = errors.New("pam: " + C.GoString(msg))
		}
	})
	return loadErr
}

// Check runs service's auth and account stacks for user with password.
// rhost is the client address, for modules that log or limit by it.
func Check(service, user, password, rhost string) error {
	if err := load(); err != nil {
		return err
	}
	cService, cUser, cRhost := C.CString(service), C.CString(user), C.CString(rhost)
	defer C.free(unsafe.Pointer(cService))
	defer C.free(unsafe.Pointer(cUser))
	defer C.free(unsafe.Pointer(cRhost))
	cPassword := C.CString(password)
	defer func() {
		C.byonas_wipe(cPassword, C.size_t(len(password)))
		C.free(unsafe.Pointer(cPassword))
	}()

	return result(C.byonas_check(cService, cUser, cPassword, cRhost))
}

// Account runs only service's account stack for user: whether the account
// may log in now, for a login that did not use the password.
func Account(service, user, rhost string) error {
	if err := load(); err != nil {
		return err
	}
	cService, cUser, cRhost := C.CString(service), C.CString(user), C.CString(rhost)
	defer C.free(unsafe.Pointer(cService))
	defer C.free(unsafe.Pointer(cUser))
	defer C.free(unsafe.Pointer(cRhost))
	return result(C.byonas_account(cService, cUser, cRhost))
}

func result(rc C.int) error {
	switch rc {
	case 0:
		return nil
	case pamNewAuthtokReqd:
		return ErrPasswordExpired
	case pamAcctExpired:
		return ErrAccountExpired
	case pamAuthErr, pamUserUnknown, pamPermDenied, pamMaxTries, pamAuthinfoUnavail, C.B_PAM_CONV_ERR:
		return ErrDenied
	default:
		return fmt.Errorf("pam: %s", C.GoString(C.byonas_strerror(rc)))
	}
}
