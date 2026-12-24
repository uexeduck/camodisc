// Adapted from camoufox/launchServer.js: accesses Playwright's
// `launchServer` method through the Playwright driver package that ships with
// playwright-go, without requiring a separate npm install.
//
// The configuration frame is one base64-encoded JSON object terminated by a
// newline. Unlike the original, stdin EOF after the frame does NOT shut the
// server down: the Go launcher detaches this process and stops it with
// SIGTERM/SIGINT instead.
const path = require('path')

// With `node launch_server.js <driverPackage>` it is argv[2]; with the Go
// launcher's `node -e <script> <driverPackage>` it is argv[1].
const driverPackage =
  process.env.CAMODISC_PLAYWRIGHT_PACKAGE ||
  process.argv[2] ||
  process.argv[1]

let playwright
try {
  playwright = require(path.join(driverPackage, 'index.js'))
} catch (error) {
  console.error(`Error loading the Playwright driver from ${driverPackage}:`, error.message)
  process.exit(1)
}

function parseOptions(data) {
  return JSON.parse(Buffer.from(data, 'base64').toString())
}

function collectData() {
  return new Promise((resolve, reject) => {
    let data = ''
    let settled = false
    const cleanup = () => {
      process.stdin.removeListener('data', onData)
      process.stdin.removeListener('end', onEnd)
      process.stdin.removeListener('close', onClose)
      process.stdin.removeListener('error', onError)
    }
    const finish = (encoded) => {
      if (settled) return
      settled = true
      cleanup()
      try {
        resolve(parseOptions(encoded))
      } catch (error) {
        reject(error)
      }
    }
    const onData = (chunk) => {
      data += chunk
      const newline = data.indexOf('\n')
      if (newline !== -1) finish(data.slice(0, newline))
    }
    const onEnd = () => finish(data)
    const onClose = () => finish(data)
    const onError = (error) => {
      if (settled) return
      settled = true
      cleanup()
      reject(error)
    }
    process.stdin.on('data', onData)
    process.stdin.once('end', onEnd)
    process.stdin.once('close', onClose)
    process.stdin.once('error', onError)
    process.stdin.resume()
  })
}

async function main() {
  const options = await collectData()
  console.info('Launching server...')
  const browserServer = await playwright.firefox.launchServer(options)
  console.log('Websocket endpoint:', browserServer.wsEndpoint())

  let closing = false
  const shutdown = async () => {
    if (closing) return
    closing = true
    try {
      await browserServer.close()
    } catch (_) {
      // Best effort during shutdown.
    }
    process.exit(0)
  }
  process.on('SIGTERM', shutdown)
  process.on('SIGINT', shutdown)

  // Keep running until signalled; stdin EOF is not a shutdown request here.
  await new Promise(() => {})
}

main().catch((error) => {
  console.error('Error launching server:', (error && error.message) || error)
  process.exit(1)
})
