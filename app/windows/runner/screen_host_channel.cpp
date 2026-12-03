#include "screen_host_channel.h"

#include <flutter/standard_method_codec.h>

using flutter::EncodableMap;
using flutter::EncodableValue;

ScreenHostChannel::ScreenHostChannel(flutter::BinaryMessenger* messenger, const std::wstring& state_dir) {
  if (!state_dir.empty()) {
    shs::ScreenHost::Options options;
    options.stateDir = state_dir;
    host_ = std::make_unique<shs::ScreenHost>(std::move(options));
    // The switch as the user left it; a ticket already waiting (the CLI
    // starts the app for one) is answered with it applied.
    if (!host_->Start(shs::ReadSavedSwitch(state_dir))) host_.reset();
  }
  channel_ = std::make_unique<flutter::MethodChannel<EncodableValue>>(
      messenger, "net.potafree.shinphony.hook/screen-host", &flutter::StandardMethodCodec::GetInstance());
  channel_->SetMethodCallHandler(
      [this](const auto& call, auto result) { Handle(call, std::move(result)); });
}

ScreenHostChannel::~ScreenHostChannel() {
  channel_->SetMethodCallHandler(nullptr);
  if (host_) host_->Stop();
}

EncodableValue ScreenHostChannel::StatusMap() {
  const shs::HostStatus s = host_->Status();
  return EncodableValue(EncodableMap{
      {EncodableValue("v"), EncodableValue(1)},
      {EncodableValue("pid"), EncodableValue(static_cast<int64_t>(s.pid))},
      {EncodableValue("startedAt"), EncodableValue(static_cast<int64_t>(s.startedAtMs))},
      {EncodableValue("enabled"), EncodableValue(s.enabled)},
      {EncodableValue("listening"), EncodableValue(s.listening)},
      {EncodableValue("port"), EncodableValue(s.port)},
      {EncodableValue("permissions"), EncodableValue(EncodableMap{
                                          {EncodableValue("screen"), EncodableValue(s.screenPermission)},
                                          {EncodableValue("input"), EncodableValue(s.inputPermission)},
                                      })},
      {EncodableValue("desktop"), EncodableValue(s.desktop)},
      {EncodableValue("session"), EncodableValue(s.session)},
  });
}

void ScreenHostChannel::Handle(const flutter::MethodCall<EncodableValue>& call,
                               std::unique_ptr<flutter::MethodResult<EncodableValue>> result) {
  const std::string& method = call.method_name();
  if (method != "setEnabled" && method != "refresh" && method != "requestScreenRecording" &&
      method != "requestAccessibility") {
    result->NotImplemented();
    return;
  }
  if (!host_) {
    result->Error("host-unavailable", "the screen host could not use the Hook state folder");
    return;
  }
  if (method == "setEnabled") {
    const auto* on = std::get_if<bool>(call.arguments());
    if (!on) {
      result->Error("bad-arguments", method);
      return;
    }
    host_->SetEnabled(*on);
  }
  result->Success(StatusMap());
}
