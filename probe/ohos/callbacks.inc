
//go:cgo_import_static ohos_load_g
//go:linkname ohos_load_g ohos_load_g
var ohos_load_g byte
//go:linkname ohosLoad runtime.ohosLoad
var ohosLoad = unsafe.Pointer(&ohos_load_g)

//go:cgo_import_static ohos_save_g
//go:linkname ohos_save_g ohos_save_g
var ohos_save_g byte
//go:linkname ohosSave runtime.ohosSave
var ohosSave = unsafe.Pointer(&ohos_save_g)
