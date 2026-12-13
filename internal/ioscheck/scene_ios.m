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

// The rotation coordinator kept for a camera, made on first use so it
// tracks the device; nil for an unknown camera. Main queue only.
static AVCaptureDeviceRotationCoordinator *coordinatorFor(NSString *identifier) API_AVAILABLE(ios(17.0)) {
    static NSMutableDictionary<NSString *, AVCaptureDeviceRotationCoordinator *> *coordinators;
    if (!coordinators) {
        coordinators = [NSMutableDictionary dictionary];
    }
    AVCaptureDeviceRotationCoordinator *coordinator = coordinators[identifier];
    if (!coordinator) {
        AVCaptureDevice *device = [AVCaptureDevice deviceWithUniqueID:identifier];
        if (!device) {
            return nil;
        }
        coordinator = [[AVCaptureDeviceRotationCoordinator alloc] initWithDevice:device previewLayer:nil];
        coordinators[identifier] = coordinator;
    }
    return coordinator;
}

// AVFoundation's clockwise angle in degrees for horizon-level capture from a
// camera, which follows how the device is held. -1 before iOS 17 or for an
// unknown camera.
int cameraCheckHorizonAngle(const char *uniqueID) {
    NSString *identifier = [NSString stringWithUTF8String:uniqueID];
    __block int angle = -1;
    onMain(^{
        if (@available(iOS 17.0, *)) {
            AVCaptureDeviceRotationCoordinator *coordinator = coordinatorFor(identifier);
            if (coordinator) {
                angle = (int)lround(coordinator.videoRotationAngleForHorizonLevelCapture);
            }
        }
    });
    return angle;
}

// AVFoundation's clockwise angle in degrees that makes a camera's frames
// upright for an interface orientation (a UIInterfaceOrientation raw value;
// another counts as portrait), whatever way the device is held. -1 before
// iOS 27 or for an unknown camera.
int cameraCheckInterfaceAngle(const char *uniqueID, int orientation) {
    NSString *identifier = [NSString stringWithUTF8String:uniqueID];
    __block int angle = -1;
    onMain(^{
        if (@available(iOS 27.0, *)) {
            AVCaptureDeviceRotationCoordinator *coordinator = coordinatorFor(identifier);
            if (coordinator) {
                AVCaptureVideoOrientation toward = orientation >= 1 && orientation <= 4 ? (AVCaptureVideoOrientation)orientation : AVCaptureVideoOrientationPortrait;
                angle = (int)lround([coordinator videoRotationAngleRelativeToDeviceOrientation:toward]);
            }
        }
    });
    return angle;
}

// Capture sessions counted by AVFoundation's own start and stop notices, so
// the check does not take the capture code's word for it.
static NSMutableSet<NSValue *> *runningSessions;
static NSLock *sessionLock;
// The last session that started, kept weakly: once the capture code drops
// it, it is gone and cannot be running.
static __weak AVCaptureSession *lastSession;
// The last started session's video connection, as AVFoundation reports it.
static int connectionMirrored = -1, connectionAdjusts = -1, connectionRotation = -1;
static BOOL interrupted;
static int interruptions;

int cameraCheckRunningSessions(void) {
    [sessionLock lock];
    int count = (int)runningSessions.count;
    [sessionLock unlock];
    return count;
}

// Whether the last started session is running at this moment, asked of the
// session itself.
int cameraCheckLastSessionRunning(void) {
    AVCaptureSession *session = lastSession;
    return session != nil && session.isRunning;
}

// Whether the last started session's video connection is mirrored, whether
// it mirrors by itself, and its rotation in degrees (-1 before iOS 17). All
// -1 before a session starts.
void cameraCheckConnection(int *mirrored, int *adjusts, int *rotation) {
    [sessionLock lock];
    *mirrored = connectionMirrored;
    *adjusts = connectionAdjusts;
    *rotation = connectionRotation;
    [sessionLock unlock];
}

// Whether a capture session is interrupted now, and how many interruptions
// there have been.
int cameraCheckInterrupted(void) {
    [sessionLock lock];
    int now = interrupted;
    [sessionLock unlock];
    return now;
}

int cameraCheckInterruptions(void) {
    [sessionLock lock];
    int count = interruptions;
    [sessionLock unlock];
    return count;
}

// A CoreVideo pixel format as its four characters, or in hexadecimal when
// they are not all printable.
static NSString *fourCharacters(FourCharCode code) {
    char c[5] = {(char)(code >> 24), (char)(code >> 16), (char)(code >> 8), (char)code, 0};
    for (int i = 0; i < 4; i++) {
        if (c[i] < ' ' || c[i] > '~') {
            return [NSString stringWithFormat:@"0x%08x", (unsigned)code];
        }
    }
    return [NSString stringWithFormat:@"'%s'", c];
}

// Logs what the started session's video output was set up to deliver
// against its camera's active format, in numbers: the format's size and
// pixel format, the width and height the output says it delivers (its
// videoSettings report them), and on iOS 26 and later the format's dynamic
// aspect ratios, the one the camera is using (the first listed, by Apple's
// header, since ntcamera never sets one) and the camera's dynamic
// dimensions, which set the size of the buffers when the format has any.
// With the connection's rotation, these tell a buffer of another size from
// one the connection turned.
static void recordOutput(AVCaptureSession *session, AVCaptureVideoDataOutput *output) {
    AVCaptureDevice *device = nil;
    for (AVCaptureInput *input in session.inputs) {
        if ([input isKindOfClass:AVCaptureDeviceInput.class]) {
            device = ((AVCaptureDeviceInput *)input).device;
        }
    }
    if (!device || !output) {
        return;
    }
    CMFormatDescriptionRef format = device.activeFormat.formatDescription;
    CMVideoDimensions size = CMVideoFormatDescriptionGetDimensions(format);
    NSDictionary *settings = output.videoSettings;
    NSNumber *width = settings[(__bridge NSString *)kCVPixelBufferWidthKey];
    NSNumber *height = settings[(__bridge NSString *)kCVPixelBufferHeightKey];
    NSNumber *pixels = settings[(__bridge NSString *)kCVPixelBufferPixelFormatTypeKey];
    NSString *dynamic = @"no dynamic aspect ratios before iOS 26";
    if (@available(iOS 26.0, *)) {
        CMVideoDimensions d = device.dynamicDimensions;
        NSArray<AVCaptureAspectRatio> *ratios = device.activeFormat.supportedDynamicAspectRatios;
        dynamic = [NSString stringWithFormat:@"%lu dynamic aspect ratios [%@], current %@, dynamic dimensions %dx%d",
                   (unsigned long)ratios.count, [ratios componentsJoinedByString:@" "],
                   device.dynamicAspectRatio ?: @"none", d.width, d.height];
    }
    NSString *text = [NSString stringWithFormat:@"video output: format %dx%d in %@, output settings %ldx%ld in %@, %@, Center Stage enabled %d and active %d",
                      size.width, size.height, fourCharacters(CMFormatDescriptionGetMediaSubType(format)),
                      (long)width.integerValue, (long)height.integerValue, fourCharacters((FourCharCode)pixels.unsignedIntValue),
                      dynamic, AVCaptureDevice.isCenterStageEnabled, device.isCenterStageActive];
    cameraCheckSessionEvent((char *)text.UTF8String);
}

static void recordConnection(AVCaptureSession *session) {
    AVCaptureConnection *connection = nil;
    AVCaptureVideoDataOutput *videoOutput = nil;
    for (AVCaptureOutput *output in session.outputs) {
        if ([output isKindOfClass:AVCaptureVideoDataOutput.class]) {
            videoOutput = (AVCaptureVideoDataOutput *)output;
            connection = [output connectionWithMediaType:AVMediaTypeVideo];
        }
    }
    recordOutput(session, videoOutput);
    int mirrored = -1, adjusts = -1, rotation = -1;
    if (connection) {
        mirrored = connection.isVideoMirrored;
        adjusts = connection.automaticallyAdjustsVideoMirroring;
        if (@available(iOS 17.0, *)) {
            rotation = (int)lround(connection.videoRotationAngle);
        }
    }
    [sessionLock lock];
    connectionMirrored = mirrored;
    connectionAdjusts = adjusts;
    connectionRotation = rotation;
    [sessionLock unlock];
    cameraCheckSessionEvent((char *)[NSString stringWithFormat:@"video connection mirrored %d, mirrors by itself %d, rotation %d",
                                     mirrored, adjusts, rotation].UTF8String);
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
        interrupted = NO;
        [sessionLock unlock];
        lastSession = note.object;
        sessionEvent(@"capture session started running");
        recordConnection(note.object);
    }];
    [center addObserverForName:AVCaptureSessionDidStopRunningNotification object:nil queue:nil
                    usingBlock:^(NSNotification *note) {
        [sessionLock lock];
        [runningSessions removeObject:[NSValue valueWithNonretainedObject:note.object]];
        // An interrupted session stops running at once: iOS posts the
        // interruption and then the stop, at the same time. Clearing the flag
        // here would end every interruption as it began. An interruption ends
        // with its own notice, or with the next start.
        [sessionLock unlock];
        sessionEvent(@"capture session stopped running");
    }];
    [center addObserverForName:AVCaptureSessionWasInterruptedNotification object:nil queue:nil
                    usingBlock:^(NSNotification *note) {
        NSNumber *reason = note.userInfo[AVCaptureSessionInterruptionReasonKey];
        [sessionLock lock];
        interrupted = YES;
        interruptions++;
        [sessionLock unlock];
        sessionEvent([NSString stringWithFormat:@"capture session interrupted, reason %ld", (long)reason.integerValue]);
    }];
    [center addObserverForName:AVCaptureSessionInterruptionEndedNotification object:nil queue:nil
                    usingBlock:^(NSNotification *note) {
        [sessionLock lock];
        interrupted = NO;
        [sessionLock unlock];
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

// Reports which half of the screen the person tapped.
@interface CameraCheckTaps : NSObject
@end

@implementation CameraCheckTaps
- (void)tapped:(UITapGestureRecognizer *)tap {
    CGFloat x = [tap locationInView:tap.view].x;
    cameraCheckTap(x < tap.view.bounds.size.width / 2 ? 0 : 1);
}
@end

static CameraCheckTaps *taps;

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
    taps = [CameraCheckTaps new];
    [stack addGestureRecognizer:[[UITapGestureRecognizer alloc] initWithTarget:taps action:@selector(tapped:)]];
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
