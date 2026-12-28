// Hosts the Go app. Gio's own launcher predates the scene life cycle that iOS requires.
#import "../../cmd/tunvi-app/TunviCamera.h"

@import UIKit;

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
