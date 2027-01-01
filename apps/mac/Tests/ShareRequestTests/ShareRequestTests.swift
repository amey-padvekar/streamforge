import XCTest

@testable import ShareRequest

final class ShareRequestTests: XCTestCase {
    private func request(_ link: String) -> ShareRequest? { ShareRequest(url: URL(string: link)!) }

    // The share page makes this link. web/viewer/src/link.test.ts checks the same text.
    private let link = "streamforge://share?server=https%3A%2F%2Fstream.example.com&session=ab12&token=cd34&key=000102030405060708090a0b0c0d0e0f&control=true"

    func testReadsTheLinkOfTheSharePage() {
        let request = request(link)
        XCTAssertEqual(request?.site, "stream.example.com")
        XCTAssertEqual(request?.allowsControl, true)
        XCTAssertEqual(request?.isEncrypted, true)
        XCTAssertEqual(request?.environment, [
            "SERVER_URL": "https://stream.example.com", "SESSION_ID": "ab12", "AGENT_TOKEN": "cd34",
            "SESSION_KEY": "000102030405060708090a0b0c0d0e0f", "ALLOW_INPUT": "true",
        ])
    }

    func testOnlyTurnsOnWhatTheLinkAsksFor() {
        let request = request("streamforge://share?server=http://localhost:8080&session=ab12&token=cd34")
        XCTAssertEqual(request?.site, "localhost:8080")
        XCTAssertEqual(request?.allowsControl, false)
        XCTAssertEqual(request?.environment, ["SERVER_URL": "http://localhost:8080", "SESSION_ID": "ab12", "AGENT_TOKEN": "cd34"])
    }

    func testWarnsAboutUnencryptedServersElsewhere() {
        XCTAssertEqual(request("streamforge://share?server=http://192.168.1.8:8080&session=ab&token=cd")?.isEncrypted, false)
        for local in ["localhost", "127.0.0.1", "[::1]"] {
            XCTAssertEqual(request("streamforge://share?server=http://\(local):8080&session=ab&token=cd")?.isEncrypted, true, local)
        }
    }

    // Any website can open such a link.
    func testRefusesAnythingElse() {
        for bad in [
            "https://share?server=https://h&session=ab&token=cd",
            "streamforge://other?server=https://h&session=ab&token=cd",
            "streamforge://share?session=ab&token=cd",
            "streamforge://share?server=file:///etc&session=ab&token=cd",
            "streamforge://share?server=https://good.example@evil.example&session=ab&token=cd",
            "streamforge://share?server=https://h/path&session=ab&token=cd",
            "streamforge://share?server=https://h&session=../x&token=cd",
            "streamforge://share?server=https://h&session=ab&token=",
            "streamforge://share?server=https://h&session=ab&token=cd&key=short",
            "streamforge://share?server=https://h&session=ab&session=ef&token=cd",
        ] {
            XCTAssertNil(request(bad), bad)
        }
    }

    func testReadsServerAddressesPeopleType() {
        XCTAssertEqual(serverAddress("stream.example.com")?.absoluteString, "https://stream.example.com")
        XCTAssertEqual(serverAddress(" http://localhost:8080/ ")?.absoluteString, "http://localhost:8080")
        XCTAssertEqual(serverAddress("localhost:8080")?.absoluteString, "http://localhost:8080")
        XCTAssertNil(serverAddress(""))
        XCTAssertNil(serverAddress("ftp://h"))
    }
}
