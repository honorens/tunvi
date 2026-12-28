#ifndef TUNVI_VPN_JNI_H
#define TUNVI_VPN_JNI_H

#include <jni.h>

JavaVM *tunviVPNJavaVM(JNIEnv *env);
jint tunviVPNStringLength(JNIEnv *env, jstring string);
const jchar *tunviVPNStringChars(JNIEnv *env, jstring string);
void tunviVPNReleaseStringChars(JNIEnv *env, jstring string, const jchar *chars);
jobject tunviVPNRetain(JNIEnv *env, jobject service);
void tunviVPNRelease(JavaVM *vm, jobject service);
int tunviVPNConfigureSocket(JavaVM *vm, jobject service, int fd, int probe);
jlong tunviVPNAttemptId(JNIEnv *env, jobject service);
void tunviVPNReportFailure(JavaVM *vm, jobject service, jlong attempt);

#endif
