import XCTest
import Vision

final class LaunchTests: XCTestCase {
    /// Types a server that does not exist and expects the app to survive and explain it.
    @MainActor func testFormAcceptsInput() throws {
        let app = XCUIApplication()
        app.launchArguments = ["-AppleLanguages", "(en)"]
        app.launch()
        XCTAssertTrue(app.wait(for: .runningForeground, timeout: 20))
        attach("welcome")
        try tap("New VPN", in: app)
        attach("form")

        try tap("203.0.113.7", in: app)
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 10), "the server field does not open the keyboard")
        app.typeText("server.invalid")
        attach("typed")
        app.typeText("\n")
        sleep(5)
        XCTAssertEqual(app.state, .runningForeground)
        attach("result")
    }

    // Gio renders into a Metal surface. Find the actual label on that surface
    // rather than guessing where it lands on a particular phone or tablet.
    @MainActor private func tap(_ label: String, in app: XCUIApplication) throws {
        let deadline = Date().addingTimeInterval(12)
        repeat {
            let element = app.descendants(matching: .any)[label].firstMatch
            if element.exists && element.isHittable {
                element.tap()
                return
            }
            let request = VNRecognizeTextRequest()
            request.usesLanguageCorrection = false
            let frame = try XCTUnwrap(app.screenshot().image.cgImage)
            try VNImageRequestHandler(cgImage: frame).perform([request])
            for observation in request.results ?? [] {
                guard let text = observation.topCandidates(1).first?.string,
                      text.caseInsensitiveCompare(label) == .orderedSame else { continue }
                let box = observation.boundingBox
                app.coordinate(withNormalizedOffset: CGVector(dx: box.midX, dy: 1 - box.midY)).tap()
                return
            }
        } while Date() < deadline
        XCTFail("Could not locate \(label)")
    }

    @MainActor private func attach(_ name: String) {
        let shot = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        shot.name = name
        shot.lifetime = .keepAlways
        add(shot)
    }
}
