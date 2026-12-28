package main

import (
	"errors"
	"net/url"

	"gioui.org/app"
	"git.wow.st/gmp/jni"
)

// Use Android's own ACTION_VIEW. The Gio AAR does not package Java classes
// from Go plugins, and opening a link must not depend on a plugin class.
type browser struct{}

func newBrowser(*app.Window) *browser { return &browser{} }
func (*browser) attach(app.ViewEvent) {}

func (*browser) open(address string) error {
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") ||
		u.Host == "" || u.User != nil || app.JavaVM() == 0 || app.AppContext() == 0 {
		return errors.New("cannot open web address")
	}
	err = jni.Do(jni.JVMFor(app.JavaVM()), func(env jni.Env) error {
		uri := jni.FindClass(env, "android/net/Uri")
		defer jni.DeleteLocalRef(env, jni.Object(uri))
		intent := jni.FindClass(env, "android/content/Intent")
		defer jni.DeleteLocalRef(env, jni.Object(intent))

		text := jni.JavaString(env, u.String())
		defer jni.DeleteLocalRef(env, jni.Object(text))
		parse := jni.GetStaticMethodID(env, uri, "parse", "(Ljava/lang/String;)Landroid/net/Uri;")
		data, err := jni.CallStaticObjectMethod(env, uri, parse, jni.Value(text))
		if err != nil {
			return err
		}
		defer jni.DeleteLocalRef(env, data)
		action := jni.JavaString(env, "android.intent.action.VIEW")
		defer jni.DeleteLocalRef(env, jni.Object(action))
		constructor := jni.GetMethodID(env, intent, "<init>", "(Ljava/lang/String;Landroid/net/Uri;)V")
		launch, err := jni.NewObject(env, intent, constructor, jni.Value(action), jni.Value(data))
		if err != nil {
			return err
		}
		defer jni.DeleteLocalRef(env, launch)
		addFlags := jni.GetMethodID(env, intent, "addFlags", "(I)Landroid/content/Intent;")
		const newTask = 0x10000000 // Intent.FLAG_ACTIVITY_NEW_TASK for an application Context.
		updated, err := jni.CallObjectMethod(env, launch, addFlags, jni.Value(newTask))
		if err != nil {
			return err
		}
		defer jni.DeleteLocalRef(env, updated)
		ctx := jni.Object(app.AppContext())
		cls := jni.GetObjectClass(env, ctx)
		defer jni.DeleteLocalRef(env, jni.Object(cls))
		start := jni.GetMethodID(env, cls, "startActivity", "(Landroid/content/Intent;)V")
		return jni.CallVoidMethod(env, ctx, start, jni.Value(launch))
	})
	if err != nil {
		return errors.New("no application could open the web address")
	}
	return nil
}
