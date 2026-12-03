import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

final class ScreenHostHelloSentTests: XCTestCase {
  func testScreenHostClientAfterTheHandoffScanSendsNoSecondHello() {
    let recorder = ClientRecorder()
    var written = Data()
    recorder.output = { written.append($0) }
    let client = ScreenHostClientSession(token: "t", helloSent: true)
    client.delegate = recorder
    client.start()
    XCTAssertTrue(written.isEmpty, "the scan already sent Hello")
    client.input(ScreenHostMessage.welcome(version: 1, width: 320, height: 240, codec: .hevc).encoded())
    let end = Date().addingTimeInterval(2)
    while Date() < end && !recorder.read({ $0.statuses.contains { $0.0 == "connected" } }) {
      RunLoop.current.run(until: Date().addingTimeInterval(0.01))
    }
    XCTAssertTrue(recorder.read { $0.statuses.contains { $0.0 == "connected" } })
    client.close()
  }
}
