package main

import (
	"context"
	"encoding/binary"
	"image"
	"time"

	"git.wow.st/gmp/jni"

	"github.com/honorens/tunvi/internal/camera"
)

const androidCameraStream = "Lapp/tunvi/CameraPreview$Stream;"

func (d *androidDriver) camera(ctx context.Context, request bool, emit func(*image.Gray)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var stream jni.Object
	var take, stop jni.MethodID
	prompt := jni.Value(0)
	if request {
		prompt = 1
	}
	err := jni.Do(d.vm, func(env jni.Env) error {
		start := jni.GetStaticMethodID(env, d.class, "startCamera", "(I)"+androidCameraStream)
		take = jni.GetStaticMethodID(env, d.class, "takeCameraFrame", "("+androidCameraStream+")[B")
		stop = jni.GetStaticMethodID(env, d.class, "stopCamera", "("+androidCameraStream+")I")
		ref, err := jni.CallStaticObjectMethod(env, d.class, start, prompt)
		if ref != 0 {
			defer jni.DeleteLocalRef(env, ref)
			if err == nil {
				stream = jni.NewGlobalRef(env, ref)
			}
			if stream == 0 {
				_, _ = jni.CallStaticIntMethod(env, d.class, stop, jni.Value(ref))
			}
		}
		return err
	})
	if err != nil || stream == 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		return camera.ErrUnavailable
	}
	defer func() {
		_ = jni.Do(d.vm, func(env jni.Env) error {
			defer jni.DeleteGlobalRef(env, stream)
			_, err := jni.CallStaticIntMethod(env, d.class, stop, jni.Value(stream))
			return err
		})
	}()

	ticks := time.NewTicker(50 * time.Millisecond)
	defer ticks.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var data []byte
		err = jni.Do(d.vm, func(env jni.Env) error {
			value, err := jni.CallStaticObjectMethod(env, d.class, take, jni.Value(stream))
			if value != 0 {
				defer jni.DeleteLocalRef(env, value)
				if err == nil {
					data = jni.GetByteArrayElements(env, jni.ByteArray(value))
				}
			}
			return err
		})
		if canceled := ctx.Err(); canceled != nil {
			return canceled
		}
		if err != nil {
			return camera.ErrUnavailable
		}
		if data != nil {
			if len(data) == 1 && data[0] == 1 {
				return camera.ErrPermission
			}
			frame := androidLumaFrame(data)
			if frame == nil {
				return camera.ErrUnavailable
			}
			emit(frame)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticks.C:
		}
	}
}

// CameraPreview sends three big-endian integers followed by packed Y pixels.
// The JNI copy belongs entirely to Go, so neither the camera nor Go will
// modify its pixels after returning the frame.
func androidLumaFrame(data []byte) *image.Gray {
	const header = 12
	if len(data) < header {
		return nil
	}
	w := int(binary.BigEndian.Uint32(data[0:4]))
	h := int(binary.BigEndian.Uint32(data[4:8]))
	rotation := binary.BigEndian.Uint32(data[8:12])
	src := data[header:]
	if w <= 0 || h <= 0 || max(w, h) > 1920 || min(w, h) > 1080 || len(src) != w*h {
		return nil
	}
	switch rotation {
	case 0:
		return &image.Gray{Pix: src, Stride: w, Rect: image.Rect(0, 0, w, h)}
	case 180:
		result := image.NewGray(image.Rect(0, 0, w, h))
		for i := range src {
			result.Pix[i] = src[len(src)-1-i]
		}
		return result
	case 90, 270:
		result := image.NewGray(image.Rect(0, 0, h, w))
		for y := range w {
			from, step := (h-1)*w+y, -w
			if rotation == 270 {
				from, step = w-1-y, w
			}
			row := result.Pix[y*h : (y+1)*h]
			for x := range row {
				row[x] = src[from]
				from += step
			}
		}
		return result
	default:
		return nil
	}
}
