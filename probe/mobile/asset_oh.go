//go:build ohos

package mobile

/*
#cgo LDFLAGS: -lasset_ndk.z
#include <asset/asset_api.h>
#include <string.h>

static uint8_t alias[] = "tailnet.node.aes256.v1";

static int getNodeKey(uint8_t *key) {
	Asset_Attr query[] = {
		{ .tag=ASSET_TAG_ALIAS, .value.blob={sizeof(alias)-1, alias} },
		{ .tag=ASSET_TAG_RETURN_TYPE, .value.u32=ASSET_RETURN_ALL },
	};
	Asset_ResultSet set = {0};
	int rc = OH_Asset_Query(query, sizeof(query)/sizeof(query[0]), &set);
	if (rc != ASSET_SUCCESS) return rc;
	Asset_Attr *secret = set.count == 1 && set.results ?
	    OH_Asset_ParseAttr(&set.results[0], ASSET_TAG_SECRET) : NULL;
	if (secret && secret->value.blob.data && secret->value.blob.size == 32) {
		memcpy(key, secret->value.blob.data, 32);
	} else {
		rc = ASSET_DATA_CORRUPTED;
	}
	OH_Asset_FreeResultSet(&set);
	return rc;
}

static int putNodeKey(uint8_t *key) {
	Asset_Attr attrs[] = {
		{ .tag=ASSET_TAG_SECRET, .value.blob={32, key} },
		{ .tag=ASSET_TAG_ALIAS, .value.blob={sizeof(alias)-1, alias} },
		{ .tag=ASSET_TAG_ACCESSIBILITY, .value.u32=ASSET_ACCESSIBILITY_DEVICE_FIRST_UNLOCKED },
		{ .tag=ASSET_TAG_SYNC_TYPE, .value.u32=ASSET_SYNC_TYPE_NEVER },
		{ .tag=ASSET_TAG_CONFLICT_RESOLUTION, .value.u32=ASSET_CONFLICT_THROW_ERROR },
	};
	return OH_Asset_Add(attrs, sizeof(attrs)/sizeof(attrs[0]));
}
*/
import "C"

import (
	"crypto/rand"
	"fmt"
)

func platformKey(create bool) ([32]byte, error) {
	var key [32]byte
	defer clear(key[:])
	rc := C.getNodeKey((*C.uint8_t)(&key[0]))
	if create && rc == C.ASSET_NOT_FOUND {
		if _, err := rand.Read(key[:]); err != nil {
			return [32]byte{}, err
		}
		rc = C.putNodeKey((*C.uint8_t)(&key[0]))
	}
	if rc != C.ASSET_SUCCESS {
		return [32]byte{}, fmt.Errorf("Asset Store %d", rc)
	}
	return key, nil
}
