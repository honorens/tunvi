package main

import (
	"context"
	"time"

	"gioui.org/app"
	"git.wow.st/gmp/jni"

	"github.com/honorens/tunvi/internal/gui"
	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/profile"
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
	opts.Vault = d
	opts.ScanFile = d.scan("importFile")
	opts.ScanCamera = d.scan("scanCamera")
}

func (d *androidDriver) Query(ctx context.Context) (vpn.SystemSnapshot, error) {
	packed, err := d.call(ctx, "query", "()I", vpn.Request{})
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
	return d.command(ctx, "connect", "(Ljava/lang/String;Ljava/lang/String;I)I", request)
}

func (d *androidDriver) Disconnect(ctx context.Context) error {
	return d.command(ctx, "disconnect", "()I", vpn.Request{})
}

func (d *androidDriver) Cancel(ctx context.Context) error {
	return d.command(ctx, "cancel", "()I", vpn.Request{})
}

func (d *androidDriver) Load(ctx context.Context) (profile.Profile, error) {
	link, _, err := d.text(ctx, "loadProfile", "()[B")
	if err != nil || link == "" {
		return profile.Profile{}, err
	}
	return profile.Parse(link)
}

func (d *androidDriver) Save(ctx context.Context, p profile.Profile) error {
	if !p.IsValid() {
		return vpn.CodeInvalidProfile
	}
	return d.command(ctx, "saveProfile", "(Ljava/lang/String;)I", vpn.Request{Profile: p})
}

func (d *androidDriver) Delete(ctx context.Context) error {
	return d.command(ctx, "deleteProfile", "()I", vpn.Request{})
}

func (d *androidDriver) scan(method string) func(context.Context) (profile.Profile, error) {
	return func(ctx context.Context) (profile.Profile, error) {
		request, err := d.call(ctx, method, "()I", vpn.Request{})
		if err != nil {
			return profile.Profile{}, err
		}
		if request < 0 && request >= -int(vpn.CodeTimeout) {
			return profile.Profile{}, vpn.Code(-request)
		}
		if request <= 0 {
			return profile.Profile{}, vpn.CodeStatusUnavailable
		}
		defer func() {
			_, _ = d.call(context.Background(), "cancelImport", "(I)I", vpn.Request{}, jni.Value(request))
		}()
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		timer := time.NewTicker(200 * time.Millisecond)
		defer timer.Stop()
		for {
			text, ready, err := d.text(ctx, "takeImportedProfile", "(I)[B", jni.Value(request))
			if err != nil {
				return profile.Profile{}, err
			}
			if ready {
				if text == "" {
					return profile.Profile{}, context.Canceled
				}
				return profile.Parse(text)
			}
			select {
			case <-ctx.Done():
				return profile.Profile{}, ctx.Err()
			case <-timer.C:
			}
		}
	}
}

func (d *androidDriver) text(ctx context.Context, name, signature string, args ...jni.Value) (text string, ready bool, err error) {
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	if err := jni.Do(d.vm, func(env jni.Env) error {
		method := jni.GetStaticMethodID(env, d.class, name, signature)
		value, err := jni.CallStaticObjectMethod(env, d.class, method, args...)
		if value != 0 {
			defer jni.DeleteLocalRef(env, value)
			text, ready = string(jni.GetByteArrayElements(env, jni.ByteArray(value))), true
		}
		return err
	}); err != nil {
		return "", false, vpn.CodeStatusUnavailable
	}
	return text, ready, nil
}

func (d *androidDriver) command(ctx context.Context, method, signature string, request vpn.Request) error {
	raw, err := d.call(ctx, method, signature, request)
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

func (d *androidDriver) call(ctx context.Context, method, signature string, request vpn.Request, args ...jni.Value) (int, error) {
	if ctx.Err() != nil {
		return 0, vpn.CodeTimeout
	}
	var result int
	err := jni.Do(d.vm, func(env jni.Env) error {
		id := jni.GetStaticMethodID(env, d.class, method, signature)
		if method == "connect" || method == "saveProfile" {
			link := jni.JavaString(env, request.Profile.Link())
			defer jni.DeleteLocalRef(env, jni.Object(link))
			args = append(args, jni.Value(link))
			if method == "connect" {
				host := jni.JavaString(env, request.Profile.Host())
				defer jni.DeleteLocalRef(env, jni.Object(host))
				args = append(args, jni.Value(host), jni.Value(request.Policy))
			}
		}
		value, err := jni.CallStaticIntMethod(env, d.class, id, args...)
		result = value
		return err
	})
	if err != nil {
		return 0, vpn.CodeStatusUnavailable
	}
	return result, nil
}
