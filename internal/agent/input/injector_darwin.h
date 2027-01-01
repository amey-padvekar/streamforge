#include <stdbool.h>
#include <stdint.h>

// Asks for the Accessibility permission when it is missing.
bool sfCanPostEvents(void);

// Each returns false when the event could not be created.
// button and held: 0 none, 1 left, 2 right, 3 middle. mods: 1 ctrl, 2 alt, 4 shift, 8 meta.
bool sfMove(double x, double y, int held);
bool sfButton(int button, bool down, double x, double y, int clicks, int mods);
bool sfWheel(int dx, int dy);
bool sfKey(uint16_t key, bool down, int mods);
