//go:build linux && cgo

package loginserver

/*
#cgo LDFLAGS: -lpam
#include <security/pam_appl.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

extern int portalPAMConvGo(int num_msg, struct pam_message **msg, struct pam_response **resp, uintptr_t handle);

static int portal_pam_conv_c(int num_msg, const struct pam_message **msg, struct pam_response **resp, void *appdata_ptr) {
	return portalPAMConvGo(num_msg, (struct pam_message **)msg, resp, (uintptr_t)appdata_ptr);
}

static int portal_pam_start(const char *service, const char *user, uintptr_t handle, pam_handle_t **pamh) {
	struct pam_conv conv;
	conv.conv = portal_pam_conv_c;
	conv.appdata_ptr = (void *)handle;
	return pam_start(service, user, &conv, pamh);
}

static char *portal_strdup(const char *s) {
	if (!s) return NULL;
	return strdup(s);
}

static struct pam_response *portal_alloc_responses(int n) {
	if (n <= 0) return NULL;
	return (struct pam_response *)calloc((size_t)n, sizeof(struct pam_response));
}

static void portal_set_response(struct pam_response *resp, int idx, char *val) {
	resp[idx].resp = val;
	resp[idx].resp_retcode = 0;
}

static void portal_free_responses(struct pam_response *resp, int n) {
	if (!resp) return;
	for (int i = 0; i < n; i++) {
		if (resp[i].resp) {
			free(resp[i].resp);
		}
	}
	free(resp);
}

static const struct pam_message *portal_msg_at(const struct pam_message **msg, int idx) {
	return msg[idx];
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"os/user"
	"runtime/cgo"
	"strconv"
	"sync"
	"unsafe"
)

// DefaultPAMService is the PAM service name used by Portal's login server.
const DefaultPAMService = "portal-login-server"

type pamConvState struct {
	password string
	err      error
}

//export portalPAMConvGo
func portalPAMConvGo(numMsg C.int, msg **C.struct_pam_message, resp **C.struct_pam_response, handle C.uintptr_t) C.int {
	if numMsg <= 0 || msg == nil || resp == nil {
		return C.PAM_CONV_ERR
	}
	st, ok := cgo.Handle(handle).Value().(*pamConvState)
	if !ok || st == nil {
		return C.PAM_CONV_ERR
	}
	r := C.portal_alloc_responses(numMsg)
	if r == nil {
		return C.PAM_BUF_ERR
	}
	for i := 0; i < int(numMsg); i++ {
		m := C.portal_msg_at(msg, C.int(i))
		if m == nil {
			C.portal_free_responses(r, numMsg)
			return C.PAM_CONV_ERR
		}
		switch m.msg_style {
		case C.PAM_PROMPT_ECHO_OFF, C.PAM_PROMPT_ECHO_ON:
			cpw := C.CString(st.password)
			dup := C.portal_strdup(cpw)
			C.free(unsafe.Pointer(cpw))
			if dup == nil {
				C.portal_free_responses(r, numMsg)
				return C.PAM_BUF_ERR
			}
			C.portal_set_response(r, C.int(i), dup)
		case C.PAM_ERROR_MSG:
			if m.msg != nil {
				st.err = errors.New(C.GoString(m.msg))
			}
		case C.PAM_TEXT_INFO:
			// Informational prompt; no reply required.
		default:
			C.portal_free_responses(r, numMsg)
			return C.PAM_CONV_ERR
		}
	}
	*resp = r
	return C.PAM_SUCCESS
}

// PAMAuthenticator authenticates Linux OS accounts through system libpam.
type PAMAuthenticator struct {
	Service string
	mu      sync.Mutex // libpam modules are not guaranteed re-entrant across concurrent calls
}

// NewPAMAuthenticator returns a Linux libpam authenticator for service.
// When service is empty, DefaultPAMService is used.
func NewPAMAuthenticator(service string) *PAMAuthenticator {
	if service == "" {
		service = DefaultPAMService
	}
	return &PAMAuthenticator{Service: service}
}

// PAMSupported reports whether native PAM authentication is compiled in.
func PAMSupported() bool { return true }

// Authenticate opens a PAM transaction, verifies username/password with
// pam_authenticate and pam_acct_mgmt, and resolves UID/GID/HomeDir.
func (p *PAMAuthenticator) Authenticate(ctx context.Context, username, password string) (*AuthResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if username == "" {
		return nil, errors.New("pam: username is required")
	}
	if p == nil {
		return nil, errors.New("pam: authenticator is nil")
	}
	service := p.Service
	if service == "" {
		service = DefaultPAMService
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	cService := C.CString(service)
	defer C.free(unsafe.Pointer(cService))
	cUser := C.CString(username)
	defer C.free(unsafe.Pointer(cUser))

	st := &pamConvState{password: password}
	h := cgo.NewHandle(st)
	defer h.Delete()

	var pamh *C.pam_handle_t
	rc := C.portal_pam_start(cService, cUser, C.uintptr_t(h), &pamh)
	if rc != C.PAM_SUCCESS {
		return nil, fmt.Errorf("pam_start(%s): %s", service, pamStrError(pamh, rc))
	}
	var lastRC C.int = C.PAM_SUCCESS
	defer func() {
		C.pam_end(pamh, lastRC)
	}()

	lastRC = C.pam_authenticate(pamh, C.PAM_DISALLOW_NULL_AUTHTOK)
	if lastRC != C.PAM_SUCCESS {
		return nil, fmt.Errorf("pam_authenticate: %s", pamStrError(pamh, lastRC))
	}
	lastRC = C.pam_acct_mgmt(pamh, C.PAM_DISALLOW_NULL_AUTHTOK)
	if lastRC != C.PAM_SUCCESS {
		return nil, fmt.Errorf("pam_acct_mgmt: %s", pamStrError(pamh, lastRC))
	}

	u, err := user.Lookup(username)
	if err != nil {
		return nil, fmt.Errorf("lookup user %q: %w", username, err)
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	return &AuthResult{
		Username: u.Username,
		UID:      uid,
		GID:      gid,
		HomeDir:  u.HomeDir,
	}, nil
}

func pamStrError(pamh *C.pam_handle_t, rc C.int) string {
	s := C.pam_strerror(pamh, rc)
	if s == nil {
		return fmt.Sprintf("error code %d", int(rc))
	}
	return C.GoString(s)
}
