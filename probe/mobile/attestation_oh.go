//go:build ohos

package mobile

/*
#cgo LDFLAGS: -lhuks_ndk.z
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <huks/native_huks_api.h>
#include <huks/native_huks_param.h>

static OH_Huks_Blob hwAlias(const char *s) {
    return (OH_Huks_Blob){.size=(uint32_t)strlen(s),.data=(uint8_t*)s};
}

static int hwParams(OH_Huks_ParamSet **set, int use) {
    OH_Huks_Param params[] = {
        {.tag=OH_HUKS_TAG_AUTH_STORAGE_LEVEL, .uint32Param=OH_HUKS_AUTH_STORAGE_LEVEL_CE},
        {.tag=OH_HUKS_TAG_ALGORITHM, .uint32Param=OH_HUKS_ALG_ECC},
        {.tag=OH_HUKS_TAG_PURPOSE, .uint32Param=OH_HUKS_KEY_PURPOSE_SIGN},
        {.tag=OH_HUKS_TAG_KEY_SIZE, .uint32Param=OH_HUKS_ECC_KEY_SIZE_256},
        {.tag=OH_HUKS_TAG_DIGEST, .uint32Param=OH_HUKS_DIGEST_SHA256},
        {.tag=OH_HUKS_TAG_KEY_OVERRIDE, .boolParam=false},
    };
    int err = OH_Huks_InitParamSet(set).errorCode;
    if (!err) err = OH_Huks_AddParams(*set, params, use ? sizeof(params)/sizeof(*params) : 1).errorCode;
    if (!err) err = OH_Huks_BuildParamSet(set).errorCode;
    return err;
}

static int hwGenerate(const char *name) {
    OH_Huks_Blob alias = hwAlias(name);
    OH_Huks_ParamSet *params = NULL;
    int err = hwParams(&params, 1);
    if (!err) err = OH_Huks_GenerateKeyItem(&alias, params, NULL).errorCode;
    OH_Huks_FreeParamSet(&params);
    return err;
}
static int hwDelete(const char *name) {
    OH_Huks_Blob alias = hwAlias(name);
    OH_Huks_ParamSet *params = NULL;
    int err = hwParams(&params, 0);
    if (!err) err = OH_Huks_DeleteKeyItem(&alias,params).errorCode;
    OH_Huks_FreeParamSet(&params);
    return err;
}
static int hwPublic(const char *name, uint8_t *dest, uint32_t *length) {
    OH_Huks_Blob alias = hwAlias(name);
    OH_Huks_Blob out = {.size=*length,.data=dest};
    OH_Huks_ParamSet *params = NULL;
    int err = hwParams(&params, 0);
    if (!err) err = OH_Huks_ExportPublicKeyItem(&alias,params,&out).errorCode;
    OH_Huks_FreeParamSet(&params);
    if (!err) *length=out.size;
    return err;
}
static int hwSign(const char *name, uint8_t *src, uint32_t size, uint8_t *dest, uint32_t *length) {
    OH_Huks_Blob alias = hwAlias(name);
    OH_Huks_ParamSet *params=NULL;
    uint8_t session[sizeof(uint64_t)]={0};
    OH_Huks_Blob handle={.size=sizeof(session), .data=session};
    OH_Huks_Blob in = {.size=size, .data=src};
    OH_Huks_Blob out = {.size=*length,.data=dest};
    int err = hwParams(&params, 1);
    if (!err) err = OH_Huks_InitSession(&alias,params,&handle,NULL).errorCode;
    if (!err) {
        err=OH_Huks_FinishSession(&handle,params,&in,&out).errorCode;
        if (err) OH_Huks_AbortSession(&handle,params);
        else *length=out.size;
    }
    OH_Huks_FreeParamSet(&params);
    return err;
}

static int hwList(OH_Huks_KeyAliasSet **aliases) {
    OH_Huks_ParamSet *params = NULL;
    int err = hwParams(&params, 0);
    if (!err) err = OH_Huks_ListAliases(params,aliases).errorCode;
    OH_Huks_FreeParamSet(&params);
    return err;
}
*/
import "C"

import (
	"fmt"
	"strings"
	"unsafe"
)

type huksStore struct{}

func init() {
	registerDeviceKeys(huksStore{})
}

func huksError(code C.int) error {
	if code == 0 {
		return nil
	}
	return fmt.Errorf("HUKS %d", code)
}

func (huksStore) generate(alias string) error {
	name := C.CString(alias)
	defer C.free(unsafe.Pointer(name))
	return huksError(C.hwGenerate(name))
}

func (huksStore) remove(alias string) error {
	name := C.CString(alias)
	defer C.free(unsafe.Pointer(name))
	return huksError(C.hwDelete(name))
}

func (huksStore) public(alias string) ([]byte, error) {
	name := C.CString(alias)
	defer C.free(unsafe.Pointer(name))
	var buf [512]byte
	n := C.uint32_t(len(buf))
	code := C.hwPublic(name, (*C.uint8_t)(&buf[0]), &n)
	if code != 0 {
		return nil, huksError(code)
	}
	if n == 0 || n > 512 {
		return nil, errHardware
	}
	return buf[:n], nil
}

func (huksStore) sign(alias string, message []byte) ([]byte, error) {
	name := C.CString(alias)
	defer C.free(unsafe.Pointer(name))
	var buf [128]byte
	n := C.uint32_t(len(buf))
	code := C.hwSign(name, (*C.uint8_t)(&message[0]), C.uint32_t(len(message)), (*C.uint8_t)(&buf[0]), &n)
	if code != 0 {
		return nil, huksError(code)
	}
	if n == 0 || n > 128 {
		return nil, errHardware
	}
	return buf[:n], nil
}

func (huksStore) aliases() ([]string, error) {
	var set *C.OH_Huks_KeyAliasSet
	code := C.hwList(&set)
	if code != 0 {
		return nil, huksError(code)
	}
	if set == nil {
		return nil, nil
	}
	defer C.OH_Huks_FreeKeyAliasSet(set)
	var names []string
	for _, b := range unsafe.Slice(set.aliases, int(set.aliasesCnt)) {
		if b.size > 0 && b.size <= 128 && b.data != nil {
			name := C.GoStringN((*C.char)(unsafe.Pointer(b.data)), C.int(b.size))
			names = append(names, strings.TrimSuffix(name, "\x00"))
		}
	}
	return names, nil
}
