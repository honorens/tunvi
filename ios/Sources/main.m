// Hosts the Go app. Gio's own launcher predates the scene life cycle that iOS requires.
#import "../../apple/TunviKeyboard.h"
#import "../../cmd/tunvi-app/TunviCamera.h"

@import UIKit;

// Implemented by the Go app archive. The string is borrowed only for this call.
extern void tunviInviteURL(char *url);

// Implemented by Gio (gioui.org/app/framework_ios.h).
@interface GioViewController : UIViewController
@end

@interface RootViewController : GioViewController
@end

@implementation RootViewController
- (UIStatusBarStyle)preferredStatusBarStyle {
	return UIStatusBarStyleLightContent;
}
// A setup takes minutes; a locked screen would suspend it.
- (void)viewDidAppear:(BOOL)animated {
	[super viewDidAppear:animated];
	UIApplication.sharedApplication.idleTimerDisabled = YES;
}
@end

// Gio's view takes text input but leaves the optional keyboard traits to UIKit.
@interface GioView : UIView <UIKeyInput>
@end

@interface GioView (TunviKeyboard)
@end

static UIKeyboardType KeyboardType = UIKeyboardTypeDefault; // main queue

@implementation GioView (TunviKeyboard)
- (UIKeyboardType)keyboardType {
	return KeyboardType;
}
@end

void TunviKeyboardDigits(bool digits) {
	dispatch_async(dispatch_get_main_queue(), ^{
		KeyboardType = digits ? UIKeyboardTypeNumberPad : UIKeyboardTypeDefault;
		for (UIScene *scene in UIApplication.sharedApplication.connectedScenes) {
			if (![scene isKindOfClass:UIWindowScene.class]) continue;
			for (UIWindow *window in ((UIWindowScene *)scene).windows) {
				for (UIView *view in window.rootViewController.viewIfLoaded.subviews) {
					// The keyboard may already be on the screen.
					if (view.isFirstResponder) [view reloadInputViews];
				}
			}
		}
	});
}

@interface SceneDelegate : UIResponder <UIWindowSceneDelegate>
@property(strong, nonatomic) UIWindow *window;
@end

@implementation SceneDelegate
- (void)scene:(UIScene *)scene willConnectToSession:(UISceneSession *)session options:(UISceneConnectionOptions *)options {
	if (![scene isKindOfClass:UIWindowScene.class]) {
		return;
	}
	self.window = [[UIWindow alloc] initWithWindowScene:(UIWindowScene *)scene];
	self.window.rootViewController = [[RootViewController alloc] initWithNibName:nil bundle:nil];
	[self.window makeKeyAndVisible];
	[self scene:scene openURLContexts:options.URLContexts];
}

- (void)scene:(UIScene *)scene openURLContexts:(NSSet<UIOpenURLContext *> *)URLContexts {
	for (UIOpenURLContext *context in URLContexts) {
		__attribute__((objc_precise_lifetime)) NSString *url = context.URL.absoluteString;
		tunviInviteURL((char *)url.UTF8String);
	}
}

- (void)windowScene:(UIWindowScene *)windowScene
	didUpdateCoordinateSpace:(id<UICoordinateSpace>)previousCoordinateSpace
	interfaceOrientation:(UIInterfaceOrientation)previousInterfaceOrientation
	traitCollection:(UITraitCollection *)previousTraitCollection {
	TunviCameraSceneUpdated(windowScene);
}

#if __IPHONE_OS_VERSION_MAX_ALLOWED >= 260000
- (void)windowScene:(UIWindowScene *)windowScene didUpdateEffectiveGeometry:(UIWindowSceneGeometry *)previousEffectiveGeometry API_AVAILABLE(ios(26.0)) {
	TunviCameraSceneUpdated(windowScene);
}
#endif
@end

@interface AppDelegate : UIResponder <UIApplicationDelegate>
@end

@implementation AppDelegate
@end

int main(int argc, char *argv[]) {
	@autoreleasepool {
		return UIApplicationMain(argc, argv, nil, NSStringFromClass(AppDelegate.class));
	}
}
