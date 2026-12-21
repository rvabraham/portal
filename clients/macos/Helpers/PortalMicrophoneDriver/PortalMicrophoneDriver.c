/*
 * Portal Microphone CoreAudio AudioServerPlugIn driver (clean-room scaffolding).
 *
 * Implements the minimal CoreAudio HAL plug-in COM interface so the bundle
 * compiles cleanly with clang on macOS 15+. Shipping into
 * /Library/Audio/Plug-Ins/HAL/ requires an Apple Developer ID signature and
 * notarization (architecture spec R13); when unsigned, `portal microphone
 * install` degrades gracefully to the `pipe_source` backend.
 */
#include <CoreAudio/AudioServerPlugIn.h>
#include <CoreFoundation/CoreFoundation.h>
#include <os/lock.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#define PORTAL_MIC_FACTORY_UUID_STR "6E6C6F72-506F-7274-616C-4D6963447276"
#define PORTAL_MIC_SAMPLE_RATE 16000.0
#define PORTAL_MIC_CHANNELS 1

enum {
    kObjectID_PlugIn = kAudioObjectPlugInObject,
    kObjectID_Device = 2,
    kObjectID_Stream_Input = 3,
};

typedef struct PortalMicState {
    AudioServerPlugInDriverInterface *interface;
    uint32_t refCount;
    AudioServerPlugInHostRef host;
    os_unfair_lock lock;
    uint64_t anchorSampleTime;
    uint64_t anchorHostTime;
    int ioRunning;
} PortalMicState;

static PortalMicState gPortalMicState = {
    .interface = NULL,
    .refCount = 1,
    .host = NULL,
    .lock = OS_UNFAIR_LOCK_INIT,
    .anchorSampleTime = 0,
    .anchorHostTime = 0,
    .ioRunning = 0,
};

static HRESULT portal_QueryInterface(void *inDriver, REFIID inUUID, LPVOID *outInterface) {
    (void)inDriver;
    if (outInterface == NULL) {
        return E_POINTER;
    }
    CFUUIDRef requested = CFUUIDCreateFromUUIDBytes(kCFAllocatorDefault, inUUID);
    if (requested == NULL) {
        return E_NOINTERFACE;
    }
    int match = CFEqual(requested, IUnknownUUID) ||
                CFEqual(requested, kAudioServerPlugInDriverInterfaceUUID);
    CFRelease(requested);
    if (match) {
        gPortalMicState.refCount++;
        *outInterface = &gPortalMicState;
        return S_OK;
    }
    *outInterface = NULL;
    return E_NOINTERFACE;
}

static ULONG portal_AddRef(void *inDriver) {
    (void)inDriver;
    return ++gPortalMicState.refCount;
}

static ULONG portal_Release(void *inDriver) {
    (void)inDriver;
    if (gPortalMicState.refCount > 0) {
        gPortalMicState.refCount--;
    }
    return gPortalMicState.refCount;
}

static OSStatus portal_Initialize(AudioServerPlugInDriverRef inDriver, AudioServerPlugInHostRef inHost) {
    (void)inDriver;
    gPortalMicState.host = inHost;
    return kAudioHardwareNoError;
}

static OSStatus portal_CreateDevice(AudioServerPlugInDriverRef inDriver, CFDictionaryRef inDescription,
                                    const AudioServerPlugInClientInfo *inClientInfo, AudioObjectID *outDeviceObjectID) {
    (void)inDriver; (void)inDescription; (void)inClientInfo; (void)outDeviceObjectID;
    return kAudioHardwareUnsupportedOperationError;
}

static OSStatus portal_DestroyDevice(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID) {
    (void)inDriver; (void)inDeviceObjectID;
    return kAudioHardwareUnsupportedOperationError;
}

static OSStatus portal_AddDeviceClient(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID,
                                       const AudioServerPlugInClientInfo *inClientInfo) {
    (void)inDriver; (void)inDeviceObjectID; (void)inClientInfo;
    return kAudioHardwareNoError;
}

static OSStatus portal_RemoveDeviceClient(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID,
                                          const AudioServerPlugInClientInfo *inClientInfo) {
    (void)inDriver; (void)inDeviceObjectID; (void)inClientInfo;
    return kAudioHardwareNoError;
}

static OSStatus portal_PerformDeviceConfigurationChange(AudioServerPlugInDriverRef inDriver,
                                                        AudioObjectID inDeviceObjectID,
                                                        UInt64 inChangeAction, void *inChangeInfo) {
    (void)inDriver; (void)inDeviceObjectID; (void)inChangeAction; (void)inChangeInfo;
    return kAudioHardwareNoError;
}

static OSStatus portal_AbortDeviceConfigurationChange(AudioServerPlugInDriverRef inDriver,
                                                      AudioObjectID inDeviceObjectID,
                                                      UInt64 inChangeAction, void *inChangeInfo) {
    (void)inDriver; (void)inDeviceObjectID; (void)inChangeAction; (void)inChangeInfo;
    return kAudioHardwareNoError;
}

static Boolean portal_HasProperty(AudioServerPlugInDriverRef inDriver, AudioObjectID inObjectID,
                                  pid_t inClientProcessID, const AudioObjectPropertyAddress *inAddress) {
    (void)inDriver; (void)inClientProcessID;
    if (inAddress == NULL) {
        return false;
    }
    if (inObjectID == kObjectID_PlugIn) {
        switch (inAddress->mSelector) {
        case kAudioObjectPropertyBaseClass:
        case kAudioObjectPropertyClass:
        case kAudioObjectPropertyOwner:
        case kAudioObjectPropertyManufacturer:
        case kAudioObjectPropertyOwnedObjects:
        case kAudioPlugInPropertyDeviceList:
        case kAudioPlugInPropertyResourceBundle:
            return true;
        default:
            return false;
        }
    }
    if (inObjectID == kObjectID_Device) {
        switch (inAddress->mSelector) {
        case kAudioObjectPropertyBaseClass:
        case kAudioObjectPropertyClass:
        case kAudioObjectPropertyOwner:
        case kAudioObjectPropertyName:
        case kAudioDevicePropertyDeviceUID:
        case kAudioDevicePropertyModelUID:
        case kAudioDevicePropertyTransportType:
        case kAudioDevicePropertyNominalSampleRate:
        case kAudioDevicePropertyDeviceIsRunning:
            return true;
        default:
            return false;
        }
    }
    return false;
}

static OSStatus portal_IsPropertySettable(AudioServerPlugInDriverRef inDriver, AudioObjectID inObjectID,
                                          pid_t inClientProcessID, const AudioObjectPropertyAddress *inAddress,
                                          Boolean *outIsSettable) {
    (void)inDriver; (void)inObjectID; (void)inClientProcessID; (void)inAddress;
    if (outIsSettable != NULL) {
        *outIsSettable = false;
    }
    return kAudioHardwareNoError;
}

static OSStatus portal_GetPropertyDataSize(AudioServerPlugInDriverRef inDriver, AudioObjectID inObjectID,
                                           pid_t inClientProcessID, const AudioObjectPropertyAddress *inAddress,
                                           UInt32 inQualifierDataSize, const void *inQualifierData, UInt32 *outDataSize) {
    (void)inDriver; (void)inClientProcessID; (void)inQualifierDataSize; (void)inQualifierData;
    if (inAddress == NULL || outDataSize == NULL) {
        return kAudioHardwareIllegalOperationError;
    }
    if (inObjectID == kObjectID_PlugIn) {
        switch (inAddress->mSelector) {
        case kAudioObjectPropertyBaseClass:
        case kAudioObjectPropertyClass:
        case kAudioObjectPropertyOwner:
            *outDataSize = sizeof(AudioClassID);
            return kAudioHardwareNoError;
        case kAudioObjectPropertyManufacturer:
        case kAudioPlugInPropertyResourceBundle:
            *outDataSize = sizeof(CFStringRef);
            return kAudioHardwareNoError;
        case kAudioObjectPropertyOwnedObjects:
        case kAudioPlugInPropertyDeviceList:
            *outDataSize = sizeof(AudioObjectID);
            return kAudioHardwareNoError;
        default:
            break;
        }
    }
    if (inObjectID == kObjectID_Device) {
        switch (inAddress->mSelector) {
        case kAudioObjectPropertyBaseClass:
        case kAudioObjectPropertyClass:
        case kAudioObjectPropertyOwner:
        case kAudioDevicePropertyTransportType:
        case kAudioDevicePropertyDeviceIsRunning:
            *outDataSize = sizeof(UInt32);
            return kAudioHardwareNoError;
        case kAudioObjectPropertyName:
        case kAudioDevicePropertyDeviceUID:
        case kAudioDevicePropertyModelUID:
            *outDataSize = sizeof(CFStringRef);
            return kAudioHardwareNoError;
        case kAudioDevicePropertyNominalSampleRate:
            *outDataSize = sizeof(Float64);
            return kAudioHardwareNoError;
        default:
            break;
        }
    }
    return kAudioHardwareUnknownPropertyError;
}

static OSStatus portal_GetPropertyData(AudioServerPlugInDriverRef inDriver, AudioObjectID inObjectID,
                                       pid_t inClientProcessID, const AudioObjectPropertyAddress *inAddress,
                                       UInt32 inQualifierDataSize, const void *inQualifierData,
                                       UInt32 inDataSize, UInt32 *outDataSize, void *outData) {
    (void)inDriver; (void)inClientProcessID; (void)inQualifierDataSize; (void)inQualifierData;
    if (inAddress == NULL || outDataSize == NULL || outData == NULL) {
        return kAudioHardwareIllegalOperationError;
    }
    if (inObjectID == kObjectID_PlugIn) {
        switch (inAddress->mSelector) {
        case kAudioObjectPropertyBaseClass:
            if (inDataSize < sizeof(AudioClassID)) return kAudioHardwareBadPropertySizeError;
            *((AudioClassID *)outData) = kAudioObjectClassID;
            *outDataSize = sizeof(AudioClassID);
            return kAudioHardwareNoError;
        case kAudioObjectPropertyClass:
            if (inDataSize < sizeof(AudioClassID)) return kAudioHardwareBadPropertySizeError;
            *((AudioClassID *)outData) = kAudioPlugInClassID;
            *outDataSize = sizeof(AudioClassID);
            return kAudioHardwareNoError;
        case kAudioObjectPropertyOwner:
            if (inDataSize < sizeof(AudioObjectID)) return kAudioHardwareBadPropertySizeError;
            *((AudioObjectID *)outData) = kAudioObjectUnknown;
            *outDataSize = sizeof(AudioObjectID);
            return kAudioHardwareNoError;
        case kAudioObjectPropertyManufacturer:
            if (inDataSize < sizeof(CFStringRef)) return kAudioHardwareBadPropertySizeError;
            *((CFStringRef *)outData) = CFSTR("Portal");
            *outDataSize = sizeof(CFStringRef);
            return kAudioHardwareNoError;
        case kAudioPlugInPropertyResourceBundle:
            if (inDataSize < sizeof(CFStringRef)) return kAudioHardwareBadPropertySizeError;
            *((CFStringRef *)outData) = CFSTR("");
            *outDataSize = sizeof(CFStringRef);
            return kAudioHardwareNoError;
        case kAudioObjectPropertyOwnedObjects:
        case kAudioPlugInPropertyDeviceList:
            if (inDataSize < sizeof(AudioObjectID)) return kAudioHardwareBadPropertySizeError;
            *((AudioObjectID *)outData) = kObjectID_Device;
            *outDataSize = sizeof(AudioObjectID);
            return kAudioHardwareNoError;
        default:
            break;
        }
    }
    if (inObjectID == kObjectID_Device) {
        switch (inAddress->mSelector) {
        case kAudioObjectPropertyBaseClass:
            if (inDataSize < sizeof(AudioClassID)) return kAudioHardwareBadPropertySizeError;
            *((AudioClassID *)outData) = kAudioObjectClassID;
            *outDataSize = sizeof(AudioClassID);
            return kAudioHardwareNoError;
        case kAudioObjectPropertyClass:
            if (inDataSize < sizeof(AudioClassID)) return kAudioHardwareBadPropertySizeError;
            *((AudioClassID *)outData) = kAudioDeviceClassID;
            *outDataSize = sizeof(AudioClassID);
            return kAudioHardwareNoError;
        case kAudioObjectPropertyOwner:
            if (inDataSize < sizeof(AudioObjectID)) return kAudioHardwareBadPropertySizeError;
            *((AudioObjectID *)outData) = kObjectID_PlugIn;
            *outDataSize = sizeof(AudioObjectID);
            return kAudioHardwareNoError;
        case kAudioObjectPropertyName:
            if (inDataSize < sizeof(CFStringRef)) return kAudioHardwareBadPropertySizeError;
            *((CFStringRef *)outData) = CFSTR("Portal Microphone");
            *outDataSize = sizeof(CFStringRef);
            return kAudioHardwareNoError;
        case kAudioDevicePropertyDeviceUID:
            if (inDataSize < sizeof(CFStringRef)) return kAudioHardwareBadPropertySizeError;
            *((CFStringRef *)outData) = CFSTR("dev.portal.app.microphone.uid");
            *outDataSize = sizeof(CFStringRef);
            return kAudioHardwareNoError;
        case kAudioDevicePropertyModelUID:
            if (inDataSize < sizeof(CFStringRef)) return kAudioHardwareBadPropertySizeError;
            *((CFStringRef *)outData) = CFSTR("dev.portal.app.microphone.model");
            *outDataSize = sizeof(CFStringRef);
            return kAudioHardwareNoError;
        case kAudioDevicePropertyTransportType:
            if (inDataSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
            *((UInt32 *)outData) = kAudioDeviceTransportTypeVirtual;
            *outDataSize = sizeof(UInt32);
            return kAudioHardwareNoError;
        case kAudioDevicePropertyNominalSampleRate:
            if (inDataSize < sizeof(Float64)) return kAudioHardwareBadPropertySizeError;
            *((Float64 *)outData) = PORTAL_MIC_SAMPLE_RATE;
            *outDataSize = sizeof(Float64);
            return kAudioHardwareNoError;
        case kAudioDevicePropertyDeviceIsRunning:
            if (inDataSize < sizeof(UInt32)) return kAudioHardwareBadPropertySizeError;
            os_unfair_lock_lock(&gPortalMicState.lock);
            *((UInt32 *)outData) = (UInt32)(gPortalMicState.ioRunning > 0 ? 1 : 0);
            os_unfair_lock_unlock(&gPortalMicState.lock);
            *outDataSize = sizeof(UInt32);
            return kAudioHardwareNoError;
        default:
            break;
        }
    }
    return kAudioHardwareUnknownPropertyError;
}

static OSStatus portal_SetPropertyData(AudioServerPlugInDriverRef inDriver, AudioObjectID inObjectID,
                                       pid_t inClientProcessID, const AudioObjectPropertyAddress *inAddress,
                                       UInt32 inQualifierDataSize, const void *inQualifierData,
                                       UInt32 inDataSize, const void *inData) {
    (void)inDriver; (void)inObjectID; (void)inClientProcessID; (void)inAddress;
    (void)inQualifierDataSize; (void)inQualifierData; (void)inDataSize; (void)inData;
    return kAudioHardwareUnsupportedOperationError;
}

static OSStatus portal_StartIO(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID, UInt32 inClientID) {
    (void)inDriver; (void)inDeviceObjectID; (void)inClientID;
    os_unfair_lock_lock(&gPortalMicState.lock);
    gPortalMicState.ioRunning++;
    os_unfair_lock_unlock(&gPortalMicState.lock);
    return kAudioHardwareNoError;
}

static OSStatus portal_StopIO(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID, UInt32 inClientID) {
    (void)inDriver; (void)inDeviceObjectID; (void)inClientID;
    os_unfair_lock_lock(&gPortalMicState.lock);
    if (gPortalMicState.ioRunning > 0) {
        gPortalMicState.ioRunning--;
    }
    os_unfair_lock_unlock(&gPortalMicState.lock);
    return kAudioHardwareNoError;
}

static OSStatus portal_GetZeroTimeStamp(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID,
                                        UInt32 inClientID, Float64 *outSampleTime, UInt64 *outHostTime, UInt64 *outSeed) {
    (void)inDriver; (void)inDeviceObjectID; (void)inClientID;
    if (outSampleTime) *outSampleTime = 0;
    if (outHostTime) *outHostTime = 0;
    if (outSeed) *outSeed = 1;
    return kAudioHardwareNoError;
}

static OSStatus portal_WillDoIOOperation(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID,
                                         UInt32 inClientID, UInt32 inOperationID, Boolean *outWillDo, Boolean *outWillDoInPlace) {
    (void)inDriver; (void)inDeviceObjectID; (void)inClientID;
    if (outWillDo) *outWillDo = (inOperationID == kAudioServerPlugInIOOperationReadInput);
    if (outWillDoInPlace) *outWillDoInPlace = true;
    return kAudioHardwareNoError;
}

static OSStatus portal_BeginIOOperation(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID,
                                        UInt32 inClientID, UInt32 inOperationID, UInt32 inIOBufferFrameSize,
                                        const AudioServerPlugInIOCycleInfo *inIOCycleInfo) {
    (void)inDriver; (void)inDeviceObjectID; (void)inClientID; (void)inOperationID;
    (void)inIOBufferFrameSize; (void)inIOCycleInfo;
    return kAudioHardwareNoError;
}

static OSStatus portal_DoIOOperation(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID,
                                     AudioObjectID inStreamObjectID, UInt32 inClientID, UInt32 inOperationID,
                                     UInt32 inIOBufferFrameSize, const AudioServerPlugInIOCycleInfo *inIOCycleInfo,
                                     void *ioMainBuffer, void *ioSecondaryBuffer) {
    (void)inDriver; (void)inDeviceObjectID; (void)inStreamObjectID; (void)inClientID;
    (void)inIOCycleInfo; (void)ioSecondaryBuffer;
    if (inOperationID == kAudioServerPlugInIOOperationReadInput && ioMainBuffer != NULL) {
        /* Silence until connected to the signed IPC ring buffer from portal server. */
        memset(ioMainBuffer, 0, (size_t)inIOBufferFrameSize * PORTAL_MIC_CHANNELS * sizeof(float));
    }
    return kAudioHardwareNoError;
}

static OSStatus portal_EndIOOperation(AudioServerPlugInDriverRef inDriver, AudioObjectID inDeviceObjectID,
                                      UInt32 inClientID, UInt32 inOperationID, UInt32 inIOBufferFrameSize,
                                      const AudioServerPlugInIOCycleInfo *inIOCycleInfo) {
    (void)inDriver; (void)inDeviceObjectID; (void)inClientID; (void)inOperationID;
    (void)inIOBufferFrameSize; (void)inIOCycleInfo;
    return kAudioHardwareNoError;
}

static AudioServerPlugInDriverInterface gPortalMicInterface = {
    ._reserved = NULL,
    .QueryInterface = portal_QueryInterface,
    .AddRef = portal_AddRef,
    .Release = portal_Release,
    .Initialize = portal_Initialize,
    .CreateDevice = portal_CreateDevice,
    .DestroyDevice = portal_DestroyDevice,
    .AddDeviceClient = portal_AddDeviceClient,
    .RemoveDeviceClient = portal_RemoveDeviceClient,
    .PerformDeviceConfigurationChange = portal_PerformDeviceConfigurationChange,
    .AbortDeviceConfigurationChange = portal_AbortDeviceConfigurationChange,
    .HasProperty = portal_HasProperty,
    .IsPropertySettable = portal_IsPropertySettable,
    .GetPropertyDataSize = portal_GetPropertyDataSize,
    .GetPropertyData = portal_GetPropertyData,
    .SetPropertyData = portal_SetPropertyData,
    .StartIO = portal_StartIO,
    .StopIO = portal_StopIO,
    .GetZeroTimeStamp = portal_GetZeroTimeStamp,
    .WillDoIOOperation = portal_WillDoIOOperation,
    .BeginIOOperation = portal_BeginIOOperation,
    .DoIOOperation = portal_DoIOOperation,
    .EndIOOperation = portal_EndIOOperation,
};

static AudioServerPlugInDriverInterface *gPortalMicInterfacePtr = &gPortalMicInterface;

__attribute__((visibility("default")))
void *PortalMicrophoneDriverFactory(CFAllocatorRef inAllocator, CFUUIDRef inRequestedTypeUUID) {
    (void)inAllocator;
    if (inRequestedTypeUUID == NULL || !CFEqual(inRequestedTypeUUID, kAudioServerPlugInTypeUUID)) {
        return NULL;
    }
    gPortalMicState.interface = gPortalMicInterfacePtr;
    gPortalMicState.refCount++;
    return &gPortalMicState;
}
