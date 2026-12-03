import datetime

from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class WorklistStepStatus(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    WORKLIST_STEP_STATUS_UNSPECIFIED: _ClassVar[WorklistStepStatus]
    WORKLIST_STEP_STATUS_SCHEDULED: _ClassVar[WorklistStepStatus]
    WORKLIST_STEP_STATUS_IN_PROGRESS: _ClassVar[WorklistStepStatus]
    WORKLIST_STEP_STATUS_COMPLETED: _ClassVar[WorklistStepStatus]
    WORKLIST_STEP_STATUS_DISCONTINUED: _ClassVar[WorklistStepStatus]
    WORKLIST_STEP_STATUS_CANCELED: _ClassVar[WorklistStepStatus]
WORKLIST_STEP_STATUS_UNSPECIFIED: WorklistStepStatus
WORKLIST_STEP_STATUS_SCHEDULED: WorklistStepStatus
WORKLIST_STEP_STATUS_IN_PROGRESS: WorklistStepStatus
WORKLIST_STEP_STATUS_COMPLETED: WorklistStepStatus
WORKLIST_STEP_STATUS_DISCONTINUED: WorklistStepStatus
WORKLIST_STEP_STATUS_CANCELED: WorklistStepStatus

class WorklistStep(_message.Message):
    __slots__ = ("id", "status", "modality", "station_ae_titles", "create_time", "update_time", "etag", "remove_time", "arrived", "attributes", "study_instance_uid", "scheduled_start_date", "scheduled_start_time")
    ID_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    MODALITY_FIELD_NUMBER: _ClassVar[int]
    STATION_AE_TITLES_FIELD_NUMBER: _ClassVar[int]
    CREATE_TIME_FIELD_NUMBER: _ClassVar[int]
    UPDATE_TIME_FIELD_NUMBER: _ClassVar[int]
    ETAG_FIELD_NUMBER: _ClassVar[int]
    REMOVE_TIME_FIELD_NUMBER: _ClassVar[int]
    ARRIVED_FIELD_NUMBER: _ClassVar[int]
    ATTRIBUTES_FIELD_NUMBER: _ClassVar[int]
    STUDY_INSTANCE_UID_FIELD_NUMBER: _ClassVar[int]
    SCHEDULED_START_DATE_FIELD_NUMBER: _ClassVar[int]
    SCHEDULED_START_TIME_FIELD_NUMBER: _ClassVar[int]
    id: str
    status: WorklistStepStatus
    modality: str
    station_ae_titles: _containers.RepeatedScalarFieldContainer[str]
    create_time: _timestamp_pb2.Timestamp
    update_time: _timestamp_pb2.Timestamp
    etag: str
    remove_time: _timestamp_pb2.Timestamp
    arrived: bool
    attributes: str
    study_instance_uid: str
    scheduled_start_date: str
    scheduled_start_time: str
    def __init__(self, id: _Optional[str] = ..., status: _Optional[_Union[WorklistStepStatus, str]] = ..., modality: _Optional[str] = ..., station_ae_titles: _Optional[_Iterable[str]] = ..., create_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., update_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., etag: _Optional[str] = ..., remove_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., arrived: _Optional[bool] = ..., attributes: _Optional[str] = ..., study_instance_uid: _Optional[str] = ..., scheduled_start_date: _Optional[str] = ..., scheduled_start_time: _Optional[str] = ...) -> None: ...

class CreateStepRequest(_message.Message):
    __slots__ = ("tenant", "attributes", "idempotency_key")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ATTRIBUTES_FIELD_NUMBER: _ClassVar[int]
    IDEMPOTENCY_KEY_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    attributes: str
    idempotency_key: str
    def __init__(self, tenant: _Optional[str] = ..., attributes: _Optional[str] = ..., idempotency_key: _Optional[str] = ...) -> None: ...

class CreateStepResponse(_message.Message):
    __slots__ = ("step", "study_instance_uid")
    STEP_FIELD_NUMBER: _ClassVar[int]
    STUDY_INSTANCE_UID_FIELD_NUMBER: _ClassVar[int]
    step: WorklistStep
    study_instance_uid: str
    def __init__(self, step: _Optional[_Union[WorklistStep, _Mapping]] = ..., study_instance_uid: _Optional[str] = ...) -> None: ...

class UpdateStepRequest(_message.Message):
    __slots__ = ("tenant", "id", "attributes", "etag")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    ATTRIBUTES_FIELD_NUMBER: _ClassVar[int]
    ETAG_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    attributes: str
    etag: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ..., attributes: _Optional[str] = ..., etag: _Optional[str] = ...) -> None: ...

class UpdateStepResponse(_message.Message):
    __slots__ = ("step",)
    STEP_FIELD_NUMBER: _ClassVar[int]
    step: WorklistStep
    def __init__(self, step: _Optional[_Union[WorklistStep, _Mapping]] = ...) -> None: ...

class CancelStepRequest(_message.Message):
    __slots__ = ("tenant", "id")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class CancelStepResponse(_message.Message):
    __slots__ = ("step",)
    STEP_FIELD_NUMBER: _ClassVar[int]
    step: WorklistStep
    def __init__(self, step: _Optional[_Union[WorklistStep, _Mapping]] = ...) -> None: ...

class GetStepRequest(_message.Message):
    __slots__ = ("tenant", "id")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class GetStepResponse(_message.Message):
    __slots__ = ("step",)
    STEP_FIELD_NUMBER: _ClassVar[int]
    step: WorklistStep
    def __init__(self, step: _Optional[_Union[WorklistStep, _Mapping]] = ...) -> None: ...

class ListStepsRequest(_message.Message):
    __slots__ = ("tenant", "status", "page_size", "page_token", "study_instance_uid")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    STUDY_INSTANCE_UID_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    status: WorklistStepStatus
    page_size: int
    page_token: str
    study_instance_uid: str
    def __init__(self, tenant: _Optional[str] = ..., status: _Optional[_Union[WorklistStepStatus, str]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., study_instance_uid: _Optional[str] = ...) -> None: ...

class ListStepsResponse(_message.Message):
    __slots__ = ("steps", "next_page_token", "counts")
    STEPS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    COUNTS_FIELD_NUMBER: _ClassVar[int]
    steps: _containers.RepeatedCompositeFieldContainer[WorklistStep]
    next_page_token: str
    counts: _containers.RepeatedCompositeFieldContainer[WorklistStatusCount]
    def __init__(self, steps: _Optional[_Iterable[_Union[WorklistStep, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., counts: _Optional[_Iterable[_Union[WorklistStatusCount, _Mapping]]] = ...) -> None: ...

class WorklistStatusCount(_message.Message):
    __slots__ = ("status", "steps")
    STATUS_FIELD_NUMBER: _ClassVar[int]
    STEPS_FIELD_NUMBER: _ClassVar[int]
    status: WorklistStepStatus
    steps: int
    def __init__(self, status: _Optional[_Union[WorklistStepStatus, str]] = ..., steps: _Optional[int] = ...) -> None: ...
