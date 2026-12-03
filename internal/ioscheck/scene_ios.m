//go:build ios && cgo && ntcamera_devicecheck

#import <AVFoundation/AVFoundation.h>
#import <UIKit/UIKit.h>
#include "_cgo_export.h"

static UILabel *statusLabel;
static UIImageView *frameView;
static UIWindowScene *checkScene;

// Runs block on the main queue and waits for it, from any thread.
static void onMain(dispatch_block_t block) {
    if ([NSThread isMainThread]) {
        block();
    } else {
        dispatch_sync(dispatch_get_main_queue(), block);
    }
}

void displayCameraCheck(const char *text) {
    NSString *message = [NSString stringWithUTF8String:text];
    dispatch_async(dispatch_get_main_queue(), ^{
        statusLabel.text = message;
    });
}

// Shows one RGBA frame on screen for the person running the check. The
// pixels are copied for display and never stored.
void showCameraFrame(const void *rgba, int width, int height) {
    NSData *pixels = [NSData dataWithBytes:rgba length:(NSUInteger)width * height * 4];
    dispatch_async(dispatch_get_main_queue(), ^{
        CGDataProviderRef provider = CGDataProviderCreateWithCFData((__bridge CFDataRef)pixels);
        CGColorSpaceRef space = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
        CGImageRef image = CGImageCreate(width, height, 8, 32, (size_t)width * 4, space,
                                         kCGBitmapByteOrderDefault | kCGImageAlphaNoneSkipLast,
                                         provider, NULL, false, kCGRenderingIntentDefault);
        frameView.image = image ? [UIImage imageWithCGImage:image] : nil;
        CGImageRelease(image);
        CGColorSpaceRelease(space);
        CGDataProviderRelease(provider);
    });
}

void clearCameraFrame(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        frameView.image = nil;
    });
}

// The check scene's UIInterfaceOrientation raw value, 0 before it connects.
int cameraCheckInterfaceOrientation(void) {
    __block int orientation = 0;
    onMain(^{
        if (checkScene) {
            orientation = (int)checkScene.effectiveGeometry.interfaceOrientation;
        }
    });
    return orientation;
}

// AVFoundation's clockwise angle in degrees for horizon-level capture from a
// camera, which follows how the device is held. -1 before iOS 17 or for an
// unknown camera. A coordinator is kept per camera so it tracks the device.
int cameraCheckHorizonAngle(const char *uniqueID) {
    NSString *identifier = [NSString stringWithUTF8String:uniqueID];
    __block int angle = -1;
    onMain(^{
        if (@available(iOS 17.0, *)) {
            static NSMutableDictionary<NSString *, AVCaptureDeviceRotationCoordinator *> *coordinators;
            if (!coordinators) {
                coordinators = [NSMutableDictionary dictionary];
            }
            AVCaptureDeviceRotationCoordinator *coordinator = coordinators[identifier];
            if (!coordinator) {
                AVCaptureDevice *device = [AVCaptureDevice deviceWithUniqueID:identifier];
                if (!device) {
                    return;
                }
                coordinator = [[AVCaptureDeviceRotationCoordinator alloc] initWithDevice:device previewLayer:nil];
                coordinators[identifier] = coordinator;
            }
            angle = (int)lround(coordinator.videoRotationAngleForHorizonLevelCapture);
        }
    });
    return angle;
}

// Capture sessions counted by AVFoundation's own start and stop notices, so
// the check does not take the capture code's word for it.
static NSMutableSet<NSValue *> *runningSessions;
static NSLock *sessionLock;

int cameraCheckRunningSessions(void) {
    [sessionLock lock];
    int count = (int)runningSessions.count;
    [sessionLock unlock];
    return count;
}

static void sessionEvent(NSString *text) {
    cameraCheckSessionEvent((char *)text.UTF8String);
}

static void observeSessions(void) {
    runningSessions = [NSMutableSet set];
    sessionLock = [NSLock new];
    NSNotificationCenter *center = NSNotificationCenter.defaultCenter;
    [center addObserverForName:AVCaptureSessionDidStartRunningNotification object:nil queue:nil
                    usingBlock:^(NSNotification *note) {
        [sessionLock lock];
        [runningSessions addObject:[NSValue valueWithNonretainedObject:note.object]];
        [sessionLock unlock];
        sessionEvent(@"capture session started running");
    }];
    [center addObserverForName:AVCaptureSessionDidStopRunningNotification object:nil queue:nil
                    usingBlock:^(NSNotification *note) {
        [sessionLock lock];
        [runningSessions removeObject:[NSValue valueWithNonretainedObject:note.object]];
        [sessionLock unlock];
        sessionEvent(@"capture session stopped running");
    }];
    [center addObserverForName:AVCaptureSessionWasInterruptedNotification object:nil queue:nil
                    usingBlock:^(NSNotification *note) {
        NSNumber *reason = note.userInfo[AVCaptureSessionInterruptionReasonKey];
        sessionEvent([NSString stringWithFormat:@"capture session interrupted, reason %ld", (long)reason.integerValue]);
    }];
    [center addObserverForName:AVCaptureSessionInterruptionEndedNotification object:nil queue:nil
                    usingBlock:^(NSNotification *note) {
        sessionEvent(@"capture session interruption ended");
    }];
    [center addObserverForName:AVCaptureSessionRuntimeErrorNotification object:nil queue:nil
                    usingBlock:^(NSNotification *note) {
        NSError *error = note.userInfo[AVCaptureSessionErrorKey];
        sessionEvent([NSString stringWithFormat:@"capture session runtime error %ld", (long)error.code]);
    }];
}

@interface CameraCheckScene : UIResponder <UIWindowSceneDelegate>
@property(nonatomic, strong) UIWindow *window;
@end

@implementation CameraCheckScene
- (void)scene:(UIScene *)scene willConnectToSession:(UISceneSession *)session
      options:(UISceneConnectionOptions *)options {
    checkScene = (UIWindowScene *)scene;
    self.window = [[UIWindow alloc] initWithWindowScene:(UIWindowScene *)scene];
    UIViewController *controller = [UIViewController new];
    statusLabel = [UILabel new];
    statusLabel.numberOfLines = 0;
    statusLabel.textAlignment = NSTextAlignmentCenter;
    statusLabel.text = @"Starting Camera Check…";
    frameView = [UIImageView new];
    frameView.contentMode = UIViewContentModeScaleAspectFit;
    UIStackView *stack = [[UIStackView alloc] initWithArrangedSubviews:@[ statusLabel, frameView ]];
    stack.axis = UILayoutConstraintAxisVertical;
    stack.distribution = UIStackViewDistributionFillEqually;
    stack.backgroundColor = UIColor.systemBackgroundColor;
    controller.view = stack;
    self.window.rootViewController = controller;
    [self.window makeKeyAndVisible];
}
- (void)sceneDidBecomeActive:(UIScene *)scene {
    cameraCheckActive();
    sessionEvent(@"scene active");
}
- (void)sceneWillResignActive:(UIScene *)scene { sessionEvent(@"scene inactive"); }
- (void)sceneDidEnterBackground:(UIScene *)scene {
    cameraCheckBackground();
    sessionEvent(@"scene in background");
}
- (void)sceneWillEnterForeground:(UIScene *)scene {
    cameraCheckForeground();
    sessionEvent(@"scene entering foreground");
}
- (void)windowScene:(UIWindowScene *)windowScene
    didUpdateEffectiveGeometry:(UIWindowSceneGeometry *)previousEffectiveGeometry API_AVAILABLE(ios(26.0)) {
    CGSize size = windowScene.effectiveGeometry.coordinateSpace.bounds.size;
    sessionEvent([NSString stringWithFormat:@"scene %.0fx%.0f points, interface orientation %ld",
                  size.width, size.height, (long)windowScene.effectiveGeometry.interfaceOrientation]);
}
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
        observeSessions();
        UIApplicationMain(1, argv, nil, NSStringFromClass(CameraCheckApp.class));
    }
}
