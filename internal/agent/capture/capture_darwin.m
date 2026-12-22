//go:build darwin && cgo

#import <CoreGraphics/CoreGraphics.h>
#import <Foundation/Foundation.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>

#include "capture_darwin.h"

static const int64_t kTimeoutNs = 5 * NSEC_PER_SEC;

// Looking up displays is slow, so the filter is kept between frames.
// The Go caller serializes access.
static SCContentFilter *cachedFilter;
static int cachedWidth, cachedHeight;

int sfHasPermission(void) { return CGPreflightScreenCaptureAccess(); }

void sfRequestPermission(void) { CGRequestScreenCaptureAccess(); }

void sfMainDisplaySize(int *width, int *height) {
  CGRect bounds = CGDisplayBounds(CGMainDisplayID());
  *width = (int)bounds.size.width;
  *height = (int)bounds.size.height;
}

static int loadFilter(void) {
  dispatch_semaphore_t done = dispatch_semaphore_create(0);
  __block SCContentFilter *found = nil;
  CGDirectDisplayID mainID = CGMainDisplayID();

  [SCShareableContent getShareableContentWithCompletionHandler:^(SCShareableContent *content, NSError *error) {
    for (SCDisplay *display in content.displays) {
      if (display.displayID == mainID) {
        found = [[SCContentFilter alloc] initWithDisplay:display excludingWindows:@[]];
      }
    }
    dispatch_semaphore_signal(done);
  }];

  if (dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, kTimeoutNs)) != 0) {
    return SF_TIMEOUT;
  }
  cachedFilter = found;
  return found ? SF_OK : SF_FAILED;
}

int sfCapture(uint8_t *dst, int width, int height) {
  @autoreleasepool {
    if (!sfHasPermission()) {
      return SF_NO_PERMISSION;
    }
    if (!cachedFilter || cachedWidth != width || cachedHeight != height) {
      int status = loadFilter();
      if (status != SF_OK) {
        return status;
      }
      cachedWidth = width;
      cachedHeight = height;
    }

    SCStreamConfiguration *config = [[SCStreamConfiguration alloc] init];
    config.width = width;
    config.height = height;

    // shortcut: one screenshot takes about 45 ms, so this tops out near 20 fps; use SCStream for more.
    dispatch_semaphore_t done = dispatch_semaphore_create(0);
    __block id captured = nil;
    [SCScreenshotManager captureImageWithFilter:cachedFilter
                                  configuration:config
                              completionHandler:^(CGImageRef image, NSError *error) {
                                captured = (__bridge id)image;
                                dispatch_semaphore_signal(done);
                              }];
    if (dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, kTimeoutNs)) != 0) {
      cachedFilter = nil;
      return SF_TIMEOUT;
    }
    if (!captured) {
      cachedFilter = nil;
      return SF_FAILED;
    }

    CGColorSpaceRef space = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
    CGContextRef ctx = CGBitmapContextCreate(dst, width, height, 8, (size_t)width * 4, space,
                                             (CGBitmapInfo)kCGImageAlphaPremultipliedLast | kCGBitmapByteOrder32Big);
    CGColorSpaceRelease(space);
    if (!ctx) {
      return SF_FAILED;
    }
    // Rounded screen corners are translucent, so draw over opaque black.
    CGContextSetRGBFillColor(ctx, 0, 0, 0, 1);
    CGContextFillRect(ctx, CGRectMake(0, 0, width, height));
    CGContextDrawImage(ctx, CGRectMake(0, 0, width, height), (__bridge CGImageRef)captured);
    CGContextRelease(ctx);
    return SF_OK;
  }
}
