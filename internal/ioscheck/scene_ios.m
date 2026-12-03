//go:build ios && cgo && ntcamera_devicecheck

#import <UIKit/UIKit.h>
#include "_cgo_export.h"

static UILabel *statusLabel;

void displayCameraCheck(const char *text) {
    NSString *message = [NSString stringWithUTF8String:text];
    dispatch_async(dispatch_get_main_queue(), ^{
        statusLabel.text = message;
    });
}

@interface CameraCheckScene : UIResponder <UIWindowSceneDelegate>
@property(nonatomic, strong) UIWindow *window;
@end

@implementation CameraCheckScene
- (void)scene:(UIScene *)scene willConnectToSession:(UISceneSession *)session
      options:(UISceneConnectionOptions *)options {
    self.window = [[UIWindow alloc] initWithWindowScene:(UIWindowScene *)scene];
    UIViewController *controller = [UIViewController new];
    statusLabel = [UILabel new];
    statusLabel.numberOfLines = 0;
    statusLabel.textAlignment = NSTextAlignmentCenter;
    statusLabel.backgroundColor = UIColor.systemBackgroundColor;
    statusLabel.text = @"Starting Camera Check…";
    controller.view = statusLabel;
    self.window.rootViewController = controller;
    [self.window makeKeyAndVisible];
}
- (void)sceneDidBecomeActive:(UIScene *)scene { cameraCheckActive(); }
- (void)sceneDidEnterBackground:(UIScene *)scene { cameraCheckBackground(); }
- (void)sceneWillEnterForeground:(UIScene *)scene { cameraCheckForeground(); }
@end

@interface CameraCheckApp : UIResponder <UIApplicationDelegate>
@end

@implementation CameraCheckApp
- (UISceneConfiguration *)application:(UIApplication *)application
    configurationForConnectingSceneSession:(UISceneSession *)session
    options:(UISceneConnectionOptions *)options {
    UISceneConfiguration *config = [[UISceneConfiguration alloc] initWithName:@"Camera Check" sessionRole:session.role];
    config.delegateClass = CameraCheckScene.class;
    return config;
}
@end

void runCameraCheck(void) {
    char *argv[] = {"CameraCheck", NULL};
    @autoreleasepool {
        UIApplicationMain(1, argv, nil, NSStringFromClass(CameraCheckApp.class));
    }
}
