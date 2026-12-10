// Copyright The Pit Project Owners. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// Please see https://officer.openpit.dev and the OWNERS file for details.

package sqlite

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func ensurePrivateDatabaseFile(path string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	var size uint32
	token := windows.GetCurrentProcessToken()
	if err := windows.GetTokenInformation(token, windows.TokenOwner, nil, 0, &size); !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		return fmt.Errorf("read token owner size: %w", err)
	}
	if size < uint32(unsafe.Sizeof(uintptr(0))) {
		return errors.New("missing token owner information")
	}
	ownerInfo := make([]byte, size)
	if err := windows.GetTokenInformation(token, windows.TokenOwner, &ownerInfo[0], size, &size); err != nil {
		return err
	}
	defaultOwner := *(**windows.SID)(unsafe.Pointer(&ownerInfo[0]))
	if defaultOwner == nil {
		return errors.New("missing token owner SID")
	}
	sid := user.User.Sid
	descriptor, err := windows.SecurityDescriptorFromString("O:" + sid.String() + "D:P(A;;FA;;;" + sid.String() + ")")
	if err != nil {
		return err
	}
	for i, name := range DatabaseFiles(path) {
		if err := secureDatabaseFile(name, i == 0, sid, defaultOwner, descriptor); err != nil {
			return fmt.Errorf("protect SQLite file %q: %w", name, err)
		}
	}
	return nil
}

// Set the ACL on the handle we inspected. An existing journal can contain
// pages from the database, and must be treated just like the main file.
func secureDatabaseFile(path string, create bool, owner, defaultOwner *windows.SID, descriptor *windows.SECURITY_DESCRIPTOR) (err error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attributes := windows.SecurityAttributes{SecurityDescriptor: descriptor}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	disposition := uint32(windows.OPEN_EXISTING)
	if create {
		disposition = windows.OPEN_ALWAYS
	}
	handle, err := windows.CreateFile(name,
		windows.READ_CONTROL|windows.WRITE_DAC|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		&attributes, disposition, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		if !create && errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return nil
		}
		return err
	}
	defer func() { err = errors.Join(err, windows.CloseHandle(handle)) }()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		return errors.New("expected a regular file")
	}
	if info.NumberOfLinks != 1 {
		return errFileHardLinked
	}
	current, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	actual, _, err := current.Owner()
	if err != nil {
		return err
	}
	if actual == nil || (!owner.Equals(actual) && !defaultOwner.Equals(actual)) {
		return errors.New("SQLite file is not owned by the token user or default owner")
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	if dacl == nil {
		return errors.New("missing private SQLite file ACL")
	}
	if err := windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.PROTECTED_DACL_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		return err
	}
	secured, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	control, _, err := secured.Control()
	if err != nil {
		return err
	}
	acl, _, err := secured.DACL()
	if err != nil {
		return err
	}
	if control&windows.SE_DACL_PROTECTED == 0 || acl == nil || acl.AceCount != 1 {
		return errors.New("filesystem did not retain the protected SQLite file ACL")
	}
	var ace, desired *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(acl, 0, &ace); err != nil {
		return err
	}
	if err := windows.GetAce(dacl, 0, &desired); err != nil {
		return err
	}
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
		ace.Header.AceFlags != 0 || ace.Mask != desired.Mask ||
		!owner.Equals((*windows.SID)(unsafe.Pointer(&ace.SidStart))) {
		return errors.New("SQLite file ACL does not restrict access to its owner")
	}
	return nil
}

func openOwnershipFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR, 0)
}

// Reserve a byte beyond the maximum SQLite file length. LockFileEx does
// not extend the file, and Windows releases the range on handle close.
func lockDatabase(file *os.File) error {
	err := windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{OffsetHigh: 0x7ffffffe})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return databaseInUse()
	}
	return err
}
