// Owner-only files and folders on Windows, with the same rules as the Hook
// CLI: owned by this user (or Administrators for an administrator), DACL
// protected, granting nobody but this user, SYSTEM and Administrators.
#pragma once

#include <string>

namespace shs {

// A regular file (one link) or folder, not a reparse point, private as above.
bool IsPrivateObject(const std::wstring& path, bool directory);
// Creates the folder with an owner-only DACL when missing.
bool CreatePrivateDirectory(const std::wstring& path);
// Creates a new file (fails when it exists) with an owner-only DACL.
bool WritePrivateFile(const std::wstring& path, const std::string& content);

}  // namespace shs
