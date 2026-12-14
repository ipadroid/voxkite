package micsmoke

/*
#include <stdlib.h>
*/
import "C"

import "unsafe"

// freeDeviceID releases a device identifier allocation.
//
// malgo's DeviceID.Pointer() allocates the identifier with C.CBytes and the
// library copies it into its own configuration without freeing the original
// allocation. The copy is made while the device is initialized, so the
// allocation can be released once the device has been created.
func freeDeviceID(pointer unsafe.Pointer) {
	if pointer == nil {
		return
	}
	C.free(pointer)
}
