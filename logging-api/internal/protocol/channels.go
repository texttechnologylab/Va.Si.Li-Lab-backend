package protocol

// Channels is the server's copy of the channel catalogue (Va.Si.Li-Lab Documentation/LoggingProtocol.md,
// section 7): channel name -> schema version -> payload schema. Segments using a channel or version
// that is not listed here are rejected. Old versions stay listed so old segments remain ingestible.
var Channels = map[string]map[int]Schema{
	// App lifecycle
	"app.start": {1: {
		"appVersion":             String,
		"unityVersion":           String,
		"platform":               String,
		"operatingSystem":        String,
		"deviceModel":            String,
		"deviceUniqueIdentifier": String,
		"gitCommit":              String,
		"gitDirty":               Bool,
		"buildInfoSource":        String,
	}},
	"app.pause":       {1: {}},
	"app.resume":      {1: {}},
	"app.focusLost":   {1: {}},
	"app.focusGained": {1: {}},
	"app.quit":        {1: {}},

	// Logging health
	"log.heartbeat": {1: {
		"recordsWritten":        Int,
		"recordsDroppedMemory":  Int,
		"recordsDroppedStorage": Int,
		"writeErrors":           Int,
		"segmentsClosed":        Int,
		"segmentsPending":       Int,
		"pendingBytes":          Int,
		"queuedJobs":            Int,
		"segmentsUploaded":      Int,
		"segmentsQuarantined":   Int,
		"uploadFailures":        Int,
		"rates":                 Array,
		"drops":                 Array,
	}},

	// Clock synchronisation (stage 2)
	"clock.sync": {1: {
		"t0":       Int, // client mono µs when the probe was sent
		"t1":       Int, // server UTC µs when the probe arrived
		"t2":       Int, // server UTC µs when the answer was sent
		"t3":       Int, // client mono µs when the answer arrived
		"rttUs":    Int,
		"offsetUs": Int, // server UTC minus client mono, estimated at the probe's midpoint
	}},

	// Sessions (stage 3)
	"session.start": {1: {
		"prevSessionId": UUID,
		"sessionIndex":  Int,
		"roomId":        String,
		"roomName":      String,
		"peerId":        String,
		"scene":         String,
		"role":          String,
		"clockSynced":   Bool,
		"clockOffsetUs": Int,
	}},
	"session.end": {1: {
		"reason": String,
	}},
	"session.roleChanged": {1: {
		"role": String,
		"mode": String,
	}},

	// Player (continuous, world space)
	"player.head":          {1: pose},
	"player.root":          {1: pose},
	"player.trackingSpace": {1: pose},
	"player.hand": {1: {
		"side":     String, // left, right
		"position": Vec3,
		"rotation": Quat,
	}},

	// Interaction (stage 4)
	"interaction.grab": {1: {
		"action":     String, // grab, release, use, unuse
		"side":       String,
		"input":      String, // hand, controller
		"interactor": String,
		"objectId":   String,
		"objectName": String,
	}},
	"interaction.ui": {1: {
		"action":      String, // select, unselect
		"side":        String,
		"input":       String,
		"interactor":  String,
		"elementId":   String,
		"elementName": String,
		"canvas":      String,
	}},

	// Objects and scene state (stage 4)
	"object.spawn": {1: {
		"objectId":       String,
		"name":           String,
		"prefab":         String,
		"catalogueIndex": Int,
		"scope":          String, // room, peer
		"origin":         String, // local, remote
		"peerId":         String,
		"position":       Vec3,
		"rotation":       Quat,
	}},
	"object.despawn": {1: {
		"objectId": String,
		"name":     String,
		"reason":   String, // despawned, peerLeft, destroyed
	}},
	"object.pose": {1: objectPose},
	"object.rest": {1: objectPose},
	"scene.snapshot": {1: {
		"reason":              String, // periodic, sessionStart
		"scene":               String,
		"level":               Int,
		"levelStatus":         String,
		"networkRootPosition": Vec3,
		"networkRootRotation": Quat,
		"objects":             Array, // {objectId, name, prefab, ownership, position, rotation}
	}},
	"level.status": {1: {
		"level":   Int,
		"levelId": Int,
		"status":  String,
	}},
	"level.changed": {1: {
		"level":   Int,
		"levelId": Int,
	}},
	"area.entered": {1: area},
	"area.exited":  {1: area},
	"avatar.selected": {1: {
		"avatarId": String,
		"platform": String,
	}},

	// Input (stage 4)
	"input.controller": {1: {
		"side":             String,
		"trigger":          Number,
		"grip":             Number,
		"thumbstick":       Vec2,
		"primaryButton":    Bool,
		"secondaryButton":  Bool,
		"thumbstickButton": Bool,
		"menuButton":       Bool,
	}},
	"input.mode": {1: {
		"mode":             String, // hands, controllers, none, other
		"activeController": String,
	}},

	// Unity console (warnings and errors by default)
	"unity.log": {1: {
		"type":       String,
		"message":    String,
		"stackTrace": String,
		"suppressed": Int,
	}},

	// Meta tracking (stage 5). Poses in Unity tracking space (relative to player.trackingSpace);
	// sampleTime is the runtime's own timestamp in OVR seconds, mapped to mono via clock.ovr.
	"meta.hand": {1: {
		"side":                 String,
		"status":               Int, // OVRPlugin.HandStatus flags
		"tracked":              Bool,
		"highConfidence":       Bool,
		"skeleton":             String, // openxr (26 joints, positions and rotations) or ovr (24 bones, local rotations)
		"scale":                Number,
		"rootPosition":         Vec3,
		"rootRotation":         Quat,
		"positions":            Array, // x, y, z per joint; empty while not tracked
		"rotations":            Array, // x, y, z, w per joint; empty while not tracked
		"pinchStrength":        Array, // per finger, thumb to pinky
		"fingerHighConfidence": Array,
		"pointerValid":         Bool,
		"pointerPosition":      Vec3,
		"pointerRotation":      Quat,
		"sampleTime":           Number,
	}},
	"meta.face": {1: {
		"valid":             Bool,
		"eyeFollowingValid": Bool,
		"expressionSet":     String, // v2 (70 weights) or v1 (63)
		"dataSource":        String, // visual, audio
		"weights":           Array,  // in the order of meta.status faceExpressions; empty while not valid
		"confidences":       Array,  // lower face, upper face
		"sampleTime":        Number,
	}},
	"meta.eyes": {1: {
		"leftValid":       Bool,
		"leftConfidence":  Number,
		"leftPosition":    Vec3,
		"leftRotation":    Quat,
		"rightValid":      Bool,
		"rightConfidence": Number,
		"rightPosition":   Vec3,
		"rightRotation":   Quat,
		"sampleTime":      Number,
	}},
	"meta.status": {1: {
		"headset":                String,
		"runtimeVersion":         String,
		"nativeSdkVersion":       String,
		"handSkeleton":           String,
		"handTrackingEnabled":    Bool,
		"faceTrackingEnabled":    Bool,
		"eyeTrackingEnabled":     Bool,
		"bodyTrackingEnabled":    Bool,
		"faceTrackingPermission": Bool,
		"eyeTrackingPermission":  Bool,
		"bodyTrackingPermission": Bool,
		"faceExpressionSet":      String,
		"faceExpressions":        Array, // names, in weight order
		"handJoints":             Array, // names, in joint order
	}},
	"clock.ovr": {1: {
		"ovrSeconds": Number, // OVRPlugin.GetTimeInSeconds() at the record's mono
	}},

	// Audio (stage 6); the samples themselves are blob records on audio.mic
	"audio.micStart": {1: {
		"run":        Int,
		"sampleRate": Int,
		"channels":   Int,
		"format":     String, // s16le
		"source":     String,
		"device":     String,
	}},
	"audio.micStop": {1: {
		"run":     Int,
		"reason":  String, // paused, gap, stopped, disabled
		"samples": Int,
	}},
	"audio.mute": {1: {
		"muted": Bool,
	}},
	// What was heard from a peer (stage 9, optional); samples on audio.remote
	"audio.remoteStart": {1: {
		"run":              Int,
		"path":             String,
		"peer":             String,
		"sampleRate":       Int, // as recorded
		"sourceSampleRate": Int, // as played back, before resampling
		"sourceChannels":   Int,
	}},
	"audio.remoteStop": {1: {
		"run":     Int,
		"path":    String,
		"peer":    String,
		"reason":  String, // stopped, peerLeft, formatChanged, sessionEnded, disabled, appPaused, gap
		"samples": Int,
	}},

	// Formerly Misc events of the Database API (/logMisc). Role, level, scene and room come from the session
	// (session.start, session.roleChanged, level.status), so they are not repeated here.
	// Unset values are sent empty ("", [], 0), never null.
	"audio.deviceVolume": {1: {
		"action":   String, // baseline, changed, restored, end
		"volume":   Int,    // device volume step
		"max":      Int,    // highest step
		"baseline": Int,    // step the scene restores to
	}},
	"restriction.hearingLoss": {1: {
		"action":         String, // drawn, on, off, ambience, ambienceStop, run
		"restrictionRun": Bool,
		"restricted":     Bool,   // whether this player has the restriction
		"profile":        String, // "" if none
		"frequencies":    Array,  // Hz
		"lossDb":         Array,  // loss per frequency, dB
		"smearing":       String,
		"candidates":     Array, // profiles the draw chose from
	}},
	"restriction.visionLoss": {1: {
		"action":         String, // drawn, on, off, run
		"restrictionRun": Bool,
		"restricted":     Bool,
		"profile":        String,
		"maxCPD":         Number, // highest visible spatial frequency, cycles per degree; 0 if none
		"candidates":     Array,
	}},
	"conversation.voices": {1: {
		"action": String, // voicesMuted, voicesUnmuted
	}},
	"tutorial.step": {1: {
		"action":   String, // started, completed, finished, left
		"step":     Int,
		"stepName": String, // "" after the last step
	}},

	// Experiments (stage 7): what the client believed at capture time; corrections go to session_assignment
	"experiment.context": {1: {
		"experimentId": OptionalUUID,
		"participant":  String, // slot, e.g. A or B
		"recording":    Bool,
	}},
	"recording.start":   {1: marker},
	"recording.stop":    {1: marker},
	"recording.aborted": {1: marker},
}

var (
	pose       = Schema{"position": Vec3, "rotation": Quat}
	objectPose = Schema{"objectId": String, "position": Vec3, "rotation": Quat}
	area       = Schema{"area": String, "areaId": String}
	marker     = Schema{"experimentId": OptionalUUID, "note": String}
)
