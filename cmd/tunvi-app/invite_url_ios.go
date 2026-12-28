package main

import "C"

//export tunviInviteURL
func tunviInviteURL(url *C.char) {
	if url != nil {
		receiveInviteURL(C.GoString(url))
	}
}
