import KubePulseKit
import SwiftUI

@main
struct KubePulseApp: App {
  var body: some Scene {
    WindowGroup {
      ContentView()
    }
  }
}

struct ContentView: View {
  var body: some View {
    Text(KubePulseKit.name)
      .font(.largeTitle)
  }
}
