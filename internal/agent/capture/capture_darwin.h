#include <stdint.h>

// Codes returned by sfCapture.
enum { SF_OK = 0, SF_NO_PERMISSION = 1, SF_TIMEOUT = 2, SF_FAILED = 3 };

int sfHasPermission(void);
void sfRequestPermission(void);

// Fills ids with the active displays and returns how many there are, at most max.
int sfDisplays(uint32_t *ids, int max);
uint32_t sfMainDisplay(void);
// Position and size in points.
void sfDisplayBounds(uint32_t id, int *x, int *y, int *width, int *height);

// Draws a display into dst as RGBA, width*height*4 bytes.
int sfCapture(uint32_t displayID, uint8_t *dst, int width, int height);
