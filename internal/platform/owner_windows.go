// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package platform

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// RestrictToOwner 给 path 设受保护的 DACL，只允许当前用户访问，不再继承父目录的权限。
// path 是目录时，此后在其中新建的文件与子目录继承同样的限制。
func RestrictToOwner(path string) error {
	user, err := currentUserSID()
	if err != nil {
		return err
	}
	return restrictTo(path, trustee(user, windows.TRUSTEE_IS_USER))
}

// RestrictToOwnerAndAdmins 同 RestrictToOwner，另外允许已提权的管理员访问：提权后的进程可能
// 属于另一个管理员账户（标准用户在 UAC 提示里输入管理员凭据）。未提权进程令牌里的
// Administrators 组只用于拒绝，不因此获得访问权。
func RestrictToOwnerAndAdmins(path string) error {
	user, err := currentUserSID()
	if err != nil {
		return err
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return fmt.Errorf("获取 Administrators 组 SID: %w", err)
	}
	return restrictTo(path, trustee(user, windows.TRUSTEE_IS_USER), trustee(admins, windows.TRUSTEE_IS_WELL_KNOWN_GROUP))
}

func currentUserSID() (*windows.SID, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("获取当前用户 SID: %w", err)
	}
	return user.User.Sid, nil
}

func trustee(sid *windows.SID, kind windows.TRUSTEE_TYPE) windows.TRUSTEE {
	return windows.TRUSTEE{
		TrusteeForm:  windows.TRUSTEE_IS_SID,
		TrusteeType:  kind,
		TrusteeValue: windows.TrusteeValueFromSID(sid),
	}
}

// restrictTo 给 path 设受保护的 DACL，只授予 trustees 完全访问。
func restrictTo(path string, trustees ...windows.TRUSTEE) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	inheritance := uint32(windows.NO_INHERITANCE)
	if info.IsDir() {
		inheritance = windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT
	}
	entries := make([]windows.EXPLICIT_ACCESS, len(trustees))
	for i, t := range trustees {
		entries[i] = windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       inheritance,
			Trustee:           t,
		}
	}
	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return fmt.Errorf("构造 DACL: %w", err)
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, acl, nil)
}

// OwnedByCurrentUser 判断 path 的属主是不是当前用户：用户本人，或本进程新建对象的默认属主。以管理员身份
// 运行（Windows Server 上的管理员默认如此）时，新建的文件与目录记在 Administrators 组名下；默认属主只能是
// 用户本人或令牌里允许当属主的组，非管理员用户建不出属主是 Administrators 的目录。
func OwnedByCurrentUser(path string) (bool, error) {
	user, err := currentUserSID()
	if err != nil {
		return false, err
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return false, err
	}
	if owner.Equals(user) {
		return true, nil
	}
	def, err := defaultOwnerSID()
	if err != nil {
		return false, err
	}
	return owner.Equals(def), nil
}

// defaultOwnerSID 返回本进程令牌里新建对象的默认属主（TOKEN_OWNER）。
func defaultOwnerSID() (*windows.SID, error) {
	token := windows.GetCurrentProcessToken()
	n := uint32(64)
	for {
		b := make([]byte, n)
		err := windows.GetTokenInformation(token, windows.TokenOwner, &b[0], n, &n)
		if err == nil {
			// TOKEN_OWNER 只有一个 SID 指针，x/sys/windows 没有对应的类型。
			return (*struct{ Owner *windows.SID })(unsafe.Pointer(&b[0])).Owner.Copy()
		}
		if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) || n <= uint32(len(b)) {
			return nil, fmt.Errorf("获取新建对象的默认属主: %w", err)
		}
	}
}

// OwnerOnly 判断 path 是否只有当前用户能访问：DACL 受保护（不继承父目录的权限），允许访问的条目都授予
// 当前用户。没有 DACL 等于人人可访问；认不出的条目类型按授予别人处理。
func OwnerOnly(path string) (bool, error) {
	user, err := currentUserSID()
	if err != nil {
		return false, err
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	control, _, err := sd.Control()
	if err != nil {
		return false, err
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		return false, nil
	}
	acl, _, err := sd.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || acl == nil {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for i := range uint32(acl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return false, err
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			if !(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(user) {
				return false, nil
			}
		default:
			return false, nil
		}
	}
	return true, nil
}
