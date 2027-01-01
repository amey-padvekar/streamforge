//go:build darwin && cgo

#include "injector_darwin.h"

#include <ApplicationServices/ApplicationServices.h>

bool sfCanPostEvents(void) { return CGPreflightPostEventAccess() || CGRequestPostEventAccess(); }

static CGEventFlags flagsFor(int mods) {
  CGEventFlags flags = 0;
  if (mods & 1) flags |= kCGEventFlagMaskControl;
  if (mods & 2) flags |= kCGEventFlagMaskAlternate;
  if (mods & 4) flags |= kCGEventFlagMaskShift;
  if (mods & 8) flags |= kCGEventFlagMaskCommand;
  return flags;
}

static bool post(CGEventRef event) {
  if (!event) return false;
  CGEventPost(kCGHIDEventTap, event);
  CFRelease(event);
  return true;
}

bool sfMove(double x, double y, int held) {
  static const CGEventType types[] = {kCGEventMouseMoved, kCGEventLeftMouseDragged, kCGEventRightMouseDragged,
                                      kCGEventOtherMouseDragged};
  static const CGMouseButton buttons[] = {kCGMouseButtonLeft, kCGMouseButtonLeft, kCGMouseButtonRight,
                                          kCGMouseButtonCenter};
  return post(CGEventCreateMouseEvent(NULL, types[held], CGPointMake(x, y), buttons[held]));
}

bool sfButton(int button, bool down, double x, double y, int clicks, int mods) {
  CGEventType type = down ? kCGEventOtherMouseDown : kCGEventOtherMouseUp;
  CGMouseButton which = kCGMouseButtonCenter;
  if (button == 1) {
    type = down ? kCGEventLeftMouseDown : kCGEventLeftMouseUp;
    which = kCGMouseButtonLeft;
  } else if (button == 2) {
    type = down ? kCGEventRightMouseDown : kCGEventRightMouseUp;
    which = kCGMouseButtonRight;
  }
  CGEventRef event = CGEventCreateMouseEvent(NULL, type, CGPointMake(x, y), which);
  if (!event) return false;
  CGEventSetIntegerValueField(event, kCGMouseEventClickState, clicks);
  CGEventSetFlags(event, flagsFor(mods));
  return post(event);
}

bool sfWheel(int dx, int dy) {
  // Browsers count down and right as positive; macOS counts up and left.
  return post(CGEventCreateScrollWheelEvent(NULL, kCGScrollEventUnitPixel, 2, -dy, -dx));
}

bool sfKey(uint16_t key, bool down, int mods) {
  CGEventRef event = CGEventCreateKeyboardEvent(NULL, key, down);
  if (!event) return false;
  CGEventSetFlags(event, flagsFor(mods));
  return post(event);
}
