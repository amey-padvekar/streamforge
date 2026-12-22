#include <stdint.h>

// Codes returned by sfCapture.
enum { SF_OK = 0, SF_NO_PERMISSION = 1, SF_TIMEOUT = 2, SF_FAILED = 3 };

int sfHasPermission(void);
void sfRequestPermission(void);
void sfMainDisplaySize(int *width, int *height);

// Draws the main display into dst as RGBA, width*height*4 bytes.
int sfCapture(uint8_t *dst, int width, int height);
