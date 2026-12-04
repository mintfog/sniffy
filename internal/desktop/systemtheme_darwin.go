// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build desktop && darwin

package desktop

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Foundation

#import <Foundation/Foundation.h>

// 外观设为「自动」时，AppleInterfaceStyle 也随当前深浅色在 Dark 与缺省之间切换。
static bool sniffySystemPrefersDark(void) {
	@autoreleasepool {
		NSString *style = [[NSUserDefaults standardUserDefaults] stringForKey:@"AppleInterfaceStyle"];
		return style != nil && [style caseInsensitiveCompare:@"Dark"] == NSOrderedSame;
	}
}
*/
import "C"

func systemPrefersDark() bool {
	return bool(C.sniffySystemPrefersDark())
}
