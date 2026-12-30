package main

import (
	"context"

	"gioui.org/app"
	"git.wow.st/gmp/jni"

	"github.com/honorens/tunvi/internal/gui"
	"github.com/honorens/tunvi/internal/vpn"
)

type androidDriver struct {
	vm    jni.JVM
	class jni.Class
}

func configureVPN(opts *gui.Options) {
	if app.JavaVM() == 0 || app.AppContext() == 0 {
		return
	}
	d := &androidDriver{vm: jni.JVMFor(app.JavaVM())}
	err := jni.Do(d.vm, func(env jni.Env) error {
		loader := jni.ClassLoaderFor(env, jni.Object(app.AppContext()))
		defer jni.DeleteLocalRef(env, loader)
		class, err := jni.LoadClass(env, loader, "app.tunvi.AndroidHost")
		if err != nil {
			return err
		}
		defer jni.DeleteLocalRef(env, jni.Object(class))
		// This class reference is retained for the lifetime of the app process.
		d.class = jni.Class(jni.NewGlobalRef(env, jni.Object(class)))
		return nil
	})
	if err != nil || d.class == 0 {
		return // Do not offer a VPN without the matching Android host.
	}
	opts.Language, _, _ = d.text(context.Background(), "languageTag", "()[B")
	opts.VPN = vpn.NewSession(d, vpn.Options{})
	opts.SetProtection = d.setProtection
	opts.SystemProtection = d.openSettings
	opts.Vault = d
	opts.ScanFile = d.scanFile
	opts.Camera = d.camera
	opts.ListenAudio = d.listenAudio
	opts.PlayAudio = d.playAudio
	opts.SaveFile = d.saveFile
	configureNearby(opts, d.networks)
}

func (d *androidDriver) Query(ctx context.Context) (vpn.SystemSnapshot, error) {
	packed, err := d.call(ctx, "query", "()I")
	if err != nil {
		return vpn.SystemSnapshot{}, err
	}
	if packed < 0 || packed>>8 > int(vpn.Failed) || packed&0xff > int(vpn.CodeTimeout) {
		return vpn.SystemSnapshot{}, vpn.CodeStatusUnavailable
	}
	state, code := vpn.State(packed>>8), vpn.Code(packed&0xff)
	// The VPN owner publishes Connected only while its VPN-bound DNS
	// probe remains fresh; a native network callback alone cannot set it.
	return vpn.SystemSnapshot{State: state, Code: code, ProbeVerified: state == vpn.Connected && code == vpn.CodeOK}, nil
}

func (d *androidDriver) Connect(ctx context.Context, request vpn.Request) error {
	killSwitch := 0
	if request.KillSwitch {
		killSwitch = 1
	}
	return d.command(ctx, "connect", "(Ljava/lang/String;Ljava/lang/String;II)I",
		request.Profile.Link(), request.Profile.Host(), int(request.Policy), killSwitch)
}

func (d *androidDriver) Disconnect(ctx context.Context) error {
	return d.command(ctx, "disconnect", "()I")
}

func (d *androidDriver) Cancel(ctx context.Context) error {
	return d.command(ctx, "cancel", "()I")
}

func (d *androidDriver) Load(ctx context.Context) (string, error) {
	text, ready, err := d.text(ctx, "loadServers", "()[B")
	if err == nil && !ready {
		err = vpn.CodeStatusUnavailable
	}
	return text, err
}

func (d *androidDriver) Save(ctx context.Context, text string) error {
	// Bytes: the JNI helper turns an empty string into null.
	return d.command(ctx, "saveServers", "([B)I", []byte(text))
}

// setProtection passes the flags of VpnProtection.java.
func (d *androidDriver) setProtection(ctx context.Context, p vpn.Protection) error {
	flags := 0
	if p.KillSwitch {
		flags |= 1
	}
	if p.Autostart {
		flags |= 2
	}
	return d.command(ctx, "protect", "(I)I", flags)
}

func (d *androidDriver) openSettings(ctx context.Context) error {
	return d.command(ctx, "openVpnSettings", "()I")
}

func (d *androidDriver) text(ctx context.Context, name, signature string, args ...jni.Value) (string, bool, error) {
	data, err := d.bytes(ctx, name, signature, args...)
	return string(data), data != nil, err
}

func (d *androidDriver) bytes(ctx context.Context, name, signature string, args ...jni.Value) (data []byte, err error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err := jni.Do(d.vm, func(env jni.Env) error {
		method := jni.GetStaticMethodID(env, d.class, name, signature)
		value, err := jni.CallStaticObjectMethod(env, d.class, method, args...)
		if value != 0 {
			defer jni.DeleteLocalRef(env, value)
			if err == nil {
				data = jni.GetByteArrayElements(env, jni.ByteArray(value))
			}
		}
		return err
	}); err != nil {
		return nil, vpn.CodeStatusUnavailable
	}
	return data, nil
}

func (d *androidDriver) command(ctx context.Context, method, signature string, args ...any) error {
	raw, err := d.call(ctx, method, signature, args...)
	if err != nil {
		return err
	}
	if raw < 0 || raw > int(vpn.CodeTimeout) {
		return vpn.CodeStatusUnavailable
	}
	if code := vpn.Code(raw); code != vpn.CodeOK {
		return code
	}
	return nil
}

// call invokes a static method that returns an integer.
func (d *androidDriver) call(ctx context.Context, method, signature string, args ...any) (int, error) {
	if ctx.Err() != nil {
		return 0, vpn.CodeTimeout
	}
	var result int
	err := jni.Do(d.vm, func(env jni.Env) error {
		values := make([]jni.Value, 0, len(args))
		for _, arg := range args {
			switch arg := arg.(type) {
			case int:
				values = append(values, jni.Value(arg))
			case jni.Object:
				values = append(values, jni.Value(arg))
			case string:
				text := jni.JavaString(env, arg)
				defer jni.DeleteLocalRef(env, jni.Object(text))
				values = append(values, jni.Value(text))
			case []byte:
				array := jni.NewByteArray(env, arg)
				defer jni.DeleteLocalRef(env, jni.Object(array))
				values = append(values, jni.Value(array))
			}
		}
		value, err := jni.CallStaticIntMethod(env, d.class, jni.GetStaticMethodID(env, d.class, method, signature), values...)
		result = value
		return err
	})
	if err != nil {
		return 0, vpn.CodeStatusUnavailable
	}
	return result, nil
}
