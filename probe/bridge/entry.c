#include <napi/native_api.h>
#include "libprobe.h"
#include <stdlib.h>
#include <unistd.h>

static napi_value text(napi_env env, char *s) {
    if (!s) {
        napi_throw_error(env, NULL, "Route calculation failed");
        return NULL;
    }
    napi_value result;
    napi_status status = napi_create_string_utf8(env, s, NAPI_AUTO_LENGTH, &result);
    free(s);
    if (status != napi_ok) {
        napi_throw_error(env, NULL, "String conversion failed");
        return NULL;
    }
    return result;
}

#ifndef HARMONY_RELEASE
static napi_value hardware_check(napi_env env, napi_callback_info info) {
    return text(env, HarmonyHardwareCheck());
}

static napi_value routes(napi_env env, napi_callback_info info) {
    return text(env, HarmonyRoutes());
}

static napi_value core(napi_env env, napi_callback_info info) {
    return text(env, HarmonyCore());
}

static napi_value local_fd(napi_env env, napi_callback_info info) {
    return text(env, HarmonyFD());
}

static napi_value status(napi_env env, napi_callback_info info) {
    return text(env, HarmonyStatus());
}
#endif

static napi_value number(napi_env env, int n) {
    napi_value ret;
    if (napi_create_int32(env, n, &ret) != napi_ok) return NULL;
    return ret;
}

#ifndef HARMONY_RELEASE
static napi_value start(napi_env env, napi_callback_info info) {
    size_t argc = 1;
    napi_value arg;
    int32_t fd;
    if (napi_get_cb_info(env, info, &argc, &arg, NULL, NULL) != napi_ok || argc != 1 ||
        napi_get_value_int32(env, arg, &fd) != napi_ok || fd < 0) {
        napi_throw_type_error(env, NULL, "Expected TUN fd");
        return NULL;
    }
    return number(env, HarmonyStart(fd));
}

static napi_value cancel(napi_env env, napi_callback_info info) {
    HarmonyCancel();
    return number(env, 0);
}

// Keep ownership of the socket used for the protect() compatibility check.
static int candidate = -1;
static napi_value prepare(napi_env env, napi_callback_info info) {
    if (candidate >= 0) return number(env, -1);
    candidate = HarmonySocket();
    return number(env, candidate);
}

static napi_value release(napi_env env, napi_callback_info info) {
    if (candidate >= 0) close(candidate);
    candidate = -1;
    return number(env, 0);
}

#endif

static napi_value network(napi_env env, napi_callback_info info, int (*apply)(char *)) {
    size_t argc = 1, len = 0;
    napi_value arg;
    char buf[8192];
    if (napi_get_cb_info(env, info, &argc, &arg, NULL, NULL) != napi_ok || argc != 1 ||
        napi_get_value_string_utf8(env, arg, buf, sizeof(buf), &len) != napi_ok || len >= sizeof(buf)-1) {
        return number(env, -1);
    }
    return number(env, apply(buf));
}

static napi_value client_start(napi_env env, napi_callback_info info) {
    return network(env, info, ClientStart);
}

static napi_value inline_file_id(napi_env env, napi_callback_info info) {
    size_t argc = 1, length = 0;
    napi_value arg;
    napi_typedarray_type type;
    void *data = NULL;
    if (napi_get_cb_info(env, info, &argc, &arg, NULL, NULL) != napi_ok || argc != 1 ||
        napi_get_typedarray_info(env, arg, &type, &length, &data, NULL, NULL) != napi_ok ||
        type != napi_uint8_array || !data || !length || length > 65536) {
        napi_throw_type_error(env, NULL, "Expected a short message");
        return NULL;
    }
    return text(env, InlineFileID(data, (int)length));
}

static napi_value network_changed(napi_env env, napi_callback_info info) {
    return network(env, info, ClientNetwork);
}

static napi_value set_exit(napi_env env, napi_callback_info info) {
    return network(env, info, ClientExit);
}

static napi_value account(napi_env env, napi_callback_info info) {
    return network(env, info, ClientAccount);
}

static napi_value seal_login(napi_env env, napi_callback_info info) {
    size_t argc = 2, len = 0, n = 0;
    napi_value args[2];
    char meta[2048], secret[2050];
    char *sealed = NULL;
    if (napi_get_cb_info(env, info, &argc, args, NULL, NULL) == napi_ok && argc == 2 &&
        napi_get_value_string_utf8(env, args[0], meta, sizeof(meta), &len) == napi_ok && len < sizeof(meta)-1 &&
        napi_get_value_string_utf8(env, args[1], secret, sizeof(secret), &n) == napi_ok && n > 0 && n <= 2048) {
        sealed = SealLogin(meta, secret, (int)n);
    }
    for (size_t i = 0; i < sizeof(secret); ++i) ((volatile char *)secret)[i] = 0;
    if (!sealed) {
        napi_throw_type_error(env, NULL, "Invalid login request");
        return NULL;
    }
    return text(env, sealed);
}

static napi_value action(napi_env env, napi_callback_info info) {
    return network(env, info, ClientAction);
}

static napi_value open_login(napi_env env, napi_callback_info info) {
    size_t argc = 1, len = 0;
    napi_value arg;
    char buf[8192];
    if (napi_get_cb_info(env, info, &argc, &arg, NULL, NULL) != napi_ok || argc != 1 ||
        napi_get_value_string_utf8(env, arg, buf, sizeof(buf), &len) != napi_ok || len >= sizeof(buf)-1) {
        napi_throw_type_error(env, NULL, "Invalid login envelope");
        return NULL;
    }
    return text(env, OpenLogin(buf));
}

static napi_value route_index(napi_env env, napi_callback_info info) {
    return network(env, info, RouteIndex);
}

static napi_value snapshot(napi_env env, napi_callback_info info) {
    return text(env, ClientSnapshot());
}

static napi_value managed(napi_env env, napi_callback_info info) {
    return text(env, Managed());
}

static napi_value attach(napi_env env, napi_callback_info info) {
    size_t argc = 2;
    int32_t gen, fd;
    napi_value args[2];
    if (napi_get_cb_info(env, info, &argc, args, NULL, NULL) != napi_ok || argc != 2 ||
        napi_get_value_int32(env,args[0],&gen) != napi_ok ||
        napi_get_value_int32(env,args[1],&fd) != napi_ok || fd < 0) return number(env,-1);
    return number(env,ClientAttach(gen,fd));
}

static napi_value detach(napi_env env, napi_callback_info info) {
    ClientDetach();
    return number(env,0);
}

static napi_value stop(napi_env env, napi_callback_info info) {
    ClientStop();
    return number(env,0);
}

static napi_value init(napi_env env, napi_value exports) {
    napi_property_descriptor props[] = {
        {.utf8name = "clientStart", .method = client_start},
        {.utf8name = "inlineFileID", .method = inline_file_id},
        {.utf8name = "networkChanged", .method = network_changed},
        {.utf8name = "setExit", .method = set_exit},
        {.utf8name = "account", .method = account},
        {.utf8name = "sealLogin", .method = seal_login},
        {.utf8name = "openLogin", .method = open_login},
        {.utf8name = "action", .method = action},
        {.utf8name = "routeIndex", .method = route_index},
        {.utf8name = "snapshot", .method = snapshot},
        {.utf8name = "managed", .method = managed},
        {.utf8name = "attach", .method = attach},
        {.utf8name = "detach", .method = detach},
        {.utf8name = "stop", .method = stop},
#ifndef HARMONY_RELEASE
        {.utf8name = "hardwareCheck", .method = hardware_check},
        {.utf8name = "core", .method = core},
        {.utf8name = "localFD", .method = local_fd},
        {.utf8name = "routes", .method = routes},
        {.utf8name = "startTun", .method = start},
        {.utf8name = "tunStatus", .method = status},
        {.utf8name = "cancelTun", .method = cancel},
        {.utf8name = "openSocket", .method = prepare},
        {.utf8name = "closeSocket", .method = release},
#endif
    };
    if (napi_define_properties(env, exports, sizeof(props)/sizeof(props[0]), props) != napi_ok) return NULL;
    return exports;
}

static napi_module mod = {.nm_version = 1, .nm_register_func = init, .nm_modname = "routeprobe"};
__attribute__((constructor)) static void register_module(void) {
    napi_module_register(&mod);
}
