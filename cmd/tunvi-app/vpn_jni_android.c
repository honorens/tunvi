#include "vpn_jni_android.h"
#include "_cgo_export.h"

JavaVM *tunviVPNJavaVM(JNIEnv *env) {
    JavaVM *vm = NULL;
    return (*env)->GetJavaVM(env, &vm) == JNI_OK ? vm : NULL;
}

jint tunviVPNStringLength(JNIEnv *env, jstring string) {
    return (*env)->GetStringLength(env, string);
}

const jchar *tunviVPNStringChars(JNIEnv *env, jstring string) {
    return (*env)->GetStringChars(env, string, NULL);
}

void tunviVPNReleaseStringChars(JNIEnv *env, jstring string, const jchar *chars) {
    (*env)->ReleaseStringChars(env, string, chars);
}

jobject tunviVPNRetain(JNIEnv *env, jobject service) {
    return (*env)->NewGlobalRef(env, service);
}

static JNIEnv *currentEnv(JavaVM *vm, int *attached) {
    JNIEnv *env = NULL;
    jint result = (*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6);
    *attached = 0;
    if (result == JNI_OK) {
        return env;
    }
    if (result != JNI_EDETACHED ||
        (*vm)->AttachCurrentThread(vm, &env, NULL) != JNI_OK) {
        return NULL;
    }
    *attached = 1;
    return env;
}

void tunviVPNRelease(JavaVM *vm, jobject service) {
    int attached;
    JNIEnv *env = currentEnv(vm, &attached);
    if (env != NULL) {
        (*env)->DeleteGlobalRef(env, service);
    }
    if (attached) {
        (*vm)->DetachCurrentThread(vm);
    }
}

int tunviVPNConfigureSocket(JavaVM *vm, jobject service, int fd, int probe) {
    int attached;
    int success = 0;
    JNIEnv *env = currentEnv(vm, &attached);
    if (env == NULL) {
        return 0;
    }
    jclass cls = (*env)->GetObjectClass(env, service);
    if (cls != NULL) {
        jmethodID method = (*env)->GetMethodID(
            env, cls, probe ? "bindProbeSocket" : "protectSocket", "(I)Z");
        if (method != NULL) {
            success = (*env)->CallBooleanMethod(env, service, method, (jint)fd) == JNI_TRUE;
        }
        (*env)->DeleteLocalRef(env, cls);
    }
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
        success = 0;
    }
    if (attached) {
        (*vm)->DetachCurrentThread(vm);
    }
    return success;
}

jlong tunviVPNAttemptId(JNIEnv *env, jobject service) {
    jlong attempt = 0;
    jclass cls = (*env)->GetObjectClass(env, service);
    if (cls != NULL) {
        jmethodID method = (*env)->GetMethodID(env, cls, "getAttemptId", "()J");
        if (method != NULL) {
            attempt = (*env)->CallLongMethod(env, service, method);
        }
        (*env)->DeleteLocalRef(env, cls);
    }
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
        return 0;
    }
    return attempt;
}

void tunviVPNReportFailure(JavaVM *vm, jobject service, jlong attempt) {
    int attached;
    JNIEnv *env = currentEnv(vm, &attached);
    if (env == NULL) {
        return;
    }
    jclass cls = (*env)->GetObjectClass(env, service);
    if (cls != NULL) {
        jmethodID method = (*env)->GetMethodID(env, cls, "onNativeFailure", "(J)V");
        if (method != NULL) {
            (*env)->CallVoidMethod(env, service, method, attempt);
        }
        (*env)->DeleteLocalRef(env, cls);
    }
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
    }
    if (attached) {
        (*vm)->DetachCurrentThread(vm);
    }
}

JNIEXPORT jstring JNICALL Java_app_tunvi_NativeVpn_start(
        JNIEnv *env, jclass cls, jstring link, jstring endpoint, jstring dns,
        jint tunFd, jobject service) {
    (void)cls;
    int code = tunviAndroidStart(env, link, endpoint, dns, tunFd, service);
    if (code == 0 || (*env)->ExceptionCheck(env)) {
        return NULL;
    }
    return (*env)->NewStringUTF(env, code == 2 ? "probe_failed" : "connect_failed");
}

JNIEXPORT jboolean JNICALL Java_app_tunvi_NativeVpn_probe(JNIEnv *env, jclass cls) {
    (void)env;
    (void)cls;
    return tunviAndroidProbe() ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT void JNICALL Java_app_tunvi_NativeVpn_stop(JNIEnv *env, jclass cls) {
    (void)env;
    (void)cls;
    tunviAndroidStop();
}
