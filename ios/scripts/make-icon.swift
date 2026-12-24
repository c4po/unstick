#!/usr/bin/env swift
// Placeholder app icon: 1024×1024, opaque RGB (App Store icons must have no alpha), no rounded corners (iOS masks it).
// Usage:  swift ios/scripts/make-icon.swift <output.png>
// Replace the PNGs in App/Assets.xcassets and Watch/Assets.xcassets with the final artwork when there is one; this script only
// exists so the build has a valid icon and the files are reproducible.
import CoreGraphics
import Foundation
import ImageIO
import UniformTypeIdentifiers

guard CommandLine.arguments.count == 2 else {
    FileHandle.standardError.write(Data("usage: make-icon.swift <output.png>\n".utf8))
    exit(2)
}
let size = 1024
let space = CGColorSpaceCreateDeviceRGB()
guard let ctx = CGContext(data: nil, width: size, height: size, bitsPerComponent: 8, bytesPerRow: 0, space: space,
                          bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue) else { exit(1) }

// Background: indigo (top-left) to teal (bottom-right).
let colors = [CGColor(red: 0.20, green: 0.22, blue: 0.80, alpha: 1), CGColor(red: 0.05, green: 0.62, blue: 0.62, alpha: 1)] as CFArray
let gradient = CGGradient(colorsSpace: space, colors: colors, locations: [0, 1])!
ctx.drawLinearGradient(gradient, start: CGPoint(x: 0, y: size), end: CGPoint(x: size, y: 0), options: [])

// Mark: a bold check, "the agent is unstuck".
ctx.setStrokeColor(CGColor(red: 1, green: 1, blue: 1, alpha: 1))
ctx.setLineWidth(128)
ctx.setLineCap(.round)
ctx.setLineJoin(.round)
ctx.move(to: CGPoint(x: 280, y: 530))
ctx.addLine(to: CGPoint(x: 450, y: 360))
ctx.addLine(to: CGPoint(x: 760, y: 700))
ctx.strokePath()

guard let image = ctx.makeImage(),
      let dest = CGImageDestinationCreateWithURL(URL(fileURLWithPath: CommandLine.arguments[1]) as CFURL, UTType.png.identifier as CFString, 1, nil)
else { exit(1) }
CGImageDestinationAddImage(dest, image, nil)
guard CGImageDestinationFinalize(dest) else { exit(1) }
