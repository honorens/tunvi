package main

// #include <jni.h>
import "C"

//export Java_app_tunvi_AndroidHost_dispatchInvite
func Java_app_tunvi_AndroidHost_dispatchInvite(env *C.JNIEnv, _ C.jclass, uri C.jstring) {
	receiveInviteURL(androidString(env, uri, 8192))
}
