package main

import (
	"context"
	"errors"
	"sync"

	"github.com/egoist/mygo/plugins/camera"
	"github.com/egoist/mygo/plugins/permissionflow"
	"github.com/egoist/mygo/ui"
)

// cameraPermission is the app's small, testable view of the platform camera
// permission state.
type cameraPermission int

const (
	camUnknown cameraPermission = iota
	camNotDetermined
	camDenied
	camGranted
	camRestricted
)

// scannerSession owns one live camera preview and its native resources.
// view is what ui.WebView renders; Close releases the camera and is safe to
// call more than once.
type scannerSession struct {
	view      ui.NativeWebView
	closeOnce sync.Once
	closeFn   func()
}

func (s *scannerSession) Close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		if s.closeFn != nil {
			s.closeFn()
		}
	})
}

// fromPermissionStatus maps by the status string so the file also compiles
// against older MyGo versions (the root module uses beta.14, which has no
// Restricted constant, while the Android build uses beta.17).
func fromPermissionStatus(st permissionflow.Status) cameraPermission {
	switch st.String() {
	case "granted":
		return camGranted
	case "not determined":
		return camNotDetermined
	case "denied":
		return camDenied
	case "restricted":
		return camRestricted
	default:
		return camUnknown
	}
}

func platformCheckCamera() (cameraPermission, error) {
	st, err := permissionflow.Check(permissionflow.Camera)
	return fromPermissionStatus(st), err
}

func platformRequestCamera(ctx context.Context) (cameraPermission, error) {
	st, err := permissionflow.Request(ctx, permissionflow.Camera)
	return fromPermissionStatus(st), err
}

func platformOpenCameraSettings() error {
	return permissionflow.OpenSettings(permissionflow.Camera)
}

// platformNewScanner creates the MyGo camera plugin preview. The camera
// plugin declares the Android CAMERA permission and feeds QR payloads to
// OnCode on the main thread; the app adds its own dedupe and session guards.
func (a *app) platformNewScanner(onCode func(string)) (*scannerSession, error) {
	if a.win == nil {
		return nil, errors.New("mobilechat: camera window is not ready")
	}
	cam, err := camera.New(a.win, camera.Options{OnCode: func(code camera.Code) {
		onCode(code.Text)
	}})
	if err != nil {
		return nil, err
	}
	return &scannerSession{view: cam, closeFn: cam.Destroy}, nil
}
