#ifndef RUNNER_SCREEN_HOST_CHANNEL_H_
#define RUNNER_SCREEN_HOST_CHANNEL_H_

#include <flutter/binary_messenger.h>
#include <flutter/encodable_value.h>
#include <flutter/method_channel.h>

#include <memory>
#include <string>

#include "screen_host/host_win.h"

// The Hook App's screen host (native/screen-host-windows): started with the
// window, stopped with it, reached from Dart over
// `net.potafree.shinphony.hook/screen-host` like the macOS runner:
// setEnabled(bool) and refresh, each answered with the host's status map
// (the status.json schema). requestScreenRecording / requestAccessibility
// need nothing on Windows and answer the status too.
class ScreenHostChannel {
 public:
  ScreenHostChannel(flutter::BinaryMessenger* messenger, const std::wstring& state_dir);
  ~ScreenHostChannel();

 private:
  flutter::EncodableValue StatusMap();
  void Handle(const flutter::MethodCall<flutter::EncodableValue>& call,
              std::unique_ptr<flutter::MethodResult<flutter::EncodableValue>> result);

  std::unique_ptr<shs::ScreenHost> host_;
  std::unique_ptr<flutter::MethodChannel<flutter::EncodableValue>> channel_;
};

#endif  // RUNNER_SCREEN_HOST_CHANNEL_H_
