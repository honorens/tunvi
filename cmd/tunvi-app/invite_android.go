package main

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"strings"
	"time"

	"git.wow.st/gmp/jni"

	"github.com/honorens/tunvi/internal/gui"
	"github.com/honorens/tunvi/internal/invite"
	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

const (
	androidCapture = "Lapp/tunvi/InviteAudio$Capture;"
	androidPlayer  = "Lapp/tunvi/InviteAudio$Playback;"
	androidMaxFile = 16 << 20 // Native document bound.
)

var (
	errAndroidInviteFile = errors.New("could not open or save the invite document")
	errAndroidAudio      = errors.New("audio unavailable")
)

func (d *androidDriver) scanFile(ctx context.Context) (profile.Profile, error) {
	request, err := d.call(ctx, "importFile", "()I")
	if err != nil {
		return profile.Profile{}, err
	}
	data, err := d.waitDocument(ctx, request)
	if err != nil {
		return profile.Profile{}, err
	}
	return invite.Read(bytes.NewReader(data))
}

func (d *androidDriver) saveFile(ctx context.Context, file invite.File) error {
	if len(file.Data) == 0 || len(file.Data) > androidMaxFile {
		return errAndroidInviteFile
	}
	request, err := d.call(ctx, "saveFile", "([BLjava/lang/String;Ljava/lang/String;)I", file.Data, file.Name, file.Type)
	if err != nil {
		return err
	}
	data, err := d.waitDocument(ctx, request)
	if err == nil && (len(data) != 1 || data[0] != 1) {
		return errAndroidInviteFile
	}
	return err
}

func (d *androidDriver) networks() []netip.Prefix {
	data, err := d.bytes(context.Background(), "localNetworks", "()[B")
	if err != nil {
		return nil
	}
	var prefixes []netip.Prefix
	for line := range strings.Lines(string(data)) {
		if prefix, err := netip.ParsePrefix(strings.TrimSpace(line)); err == nil {
			prefixes = append(prefixes, prefix)
		}
	}
	return prefixes
}

func (d *androidDriver) waitDocument(ctx context.Context, request int) ([]byte, error) {
	if request < 0 && request >= -int(vpn.CodeTimeout) {
		return nil, vpn.Code(-request)
	}
	if request <= 0 {
		return nil, vpn.CodeStatusUnavailable
	}
	defer func() {
		_, _ = d.call(context.Background(), "cancelDocument", "(I)I", request)
	}()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	ticks := time.NewTicker(100 * time.Millisecond)
	defer ticks.Stop()
	for {
		data, err := d.bytes(ctx, "takeDocument", "(I)[B", jni.Value(request))
		if err != nil {
			return nil, err
		}
		if data != nil {
			switch {
			case len(data) == 1 && data[0] == 0:
				return nil, context.Canceled
			case len(data) == 1 && data[0] == '!':
				return nil, errAndroidInviteFile
			default:
				return data, nil
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticks.C:
		}
	}
}

// startAudio retains the native handle only until the matching stop. A local
// reference is sufficient to cancel if obtaining the global reference fails.
func (d *androidDriver) startAudio(start, sig, stop, object string, args func(jni.Env) jni.Value) (jni.Object, error) {
	var handle jni.Object
	err := jni.Do(d.vm, func(env jni.Env) error {
		arg := args(env)
		if sig == "[B" {
			defer jni.DeleteLocalRef(env, jni.Object(arg))
		}
		method := jni.GetStaticMethodID(env, d.class, start, "("+sig+")"+object)
		local, err := jni.CallStaticObjectMethod(env, d.class, method, arg)
		if local != 0 {
			defer jni.DeleteLocalRef(env, local)
			if err == nil {
				handle = jni.NewGlobalRef(env, local)
			}
			if handle == 0 {
				stopMethod := jni.GetStaticMethodID(env, d.class, stop, "("+object+")I")
				_, _ = jni.CallStaticIntMethod(env, d.class, stopMethod, jni.Value(local))
			}
		}
		return err
	})
	if err != nil || handle == 0 {
		return 0, errAndroidAudio
	}
	return handle, nil
}

func (d *androidDriver) stopAudio(stop, object string, handle jni.Object) {
	_ = jni.Do(d.vm, func(env jni.Env) error {
		defer jni.DeleteGlobalRef(env, handle)
		method := jni.GetStaticMethodID(env, d.class, stop, "("+object+")I")
		_, err := jni.CallStaticIntMethod(env, d.class, method, jni.Value(handle))
		return err
	})
}

func (d *androidDriver) listenAudio(ctx context.Context) (profile.Profile, error) {
	if err := ctx.Err(); err != nil {
		return profile.Profile{}, err
	}
	handle, err := d.startAudio("startListening", "I", "stopListening", androidCapture,
		func(jni.Env) jni.Value { return invite.SampleRate })
	if err != nil {
		return profile.Profile{}, err
	}
	defer d.stopAudio("stopListening", androidCapture, handle)
	ticks := time.NewTicker(10 * time.Millisecond)
	defer ticks.Stop()
	reader := &androidPCM{ctx: ctx, driver: d, capture: handle, ticks: ticks.C}
	p, err := invite.Listen(ctx, reader)
	// The codec intentionally replaces I/O errors with a generic error. Keep
	// the platform status so the GUI can distinguish permission and cancel.
	if reader.terminal != nil {
		return profile.Profile{}, reader.terminal
	}
	return p, err
}

type androidPCM struct {
	ctx      context.Context
	driver   *androidDriver
	capture  jni.Object
	ticks    <-chan time.Time
	pending  []byte
	terminal error
}

func (r *androidPCM) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(r.pending) == 0 && r.terminal == nil {
		chunk, err := r.driver.bytes(r.ctx, "takeAudio", "("+androidCapture+")[B", jni.Value(r.capture))
		switch {
		case err != nil:
			r.terminal = err
		case len(chunk) == 1:
			switch chunk[0] {
			case 1:
				r.terminal = gui.ErrAudioPermission
			case 3:
				r.terminal = context.Canceled
			default:
				r.terminal = errAndroidAudio
			}
		case len(chunk) > 1:
			r.pending = chunk
		default:
			select {
			case <-r.ctx.Done():
				r.terminal = r.ctx.Err()
			case <-r.ticks:
			}
		}
	}
	if r.terminal != nil {
		return 0, r.terminal
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

func (d *androidDriver) playAudio(ctx context.Context, wave []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(wave) == 0 || len(wave) > androidMaxFile {
		return errAndroidAudio
	}
	handle, err := d.startAudio("startPlayback", "[B", "stopPlayback", androidPlayer,
		func(env jni.Env) jni.Value { return jni.Value(jni.NewByteArray(env, wave)) })
	if err != nil {
		return err
	}
	defer d.stopAudio("stopPlayback", androidPlayer, handle)
	ticks := time.NewTicker(50 * time.Millisecond)
	defer ticks.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		result, err := d.call(ctx, "playbackStatus", "("+androidPlayer+")I", handle)
		if err != nil {
			return err
		}
		switch result {
		case 1:
			return nil
		case -2:
			return context.Canceled
		case 0:
		default:
			return errAndroidAudio
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticks.C:
		}
	}
}
